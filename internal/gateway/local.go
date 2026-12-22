package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"
)

// Sizes and LFS SHA-256 identifiers from the publisher's Hugging Face tree.
// Neither the download URL nor the filename comes from a client.
type modelSpec struct {
	ID     string `json:"id"`
	Size   int64  `json:"size"`
	SHA256 string `json:"-"`
	URL    string `json:"-"`
}

var catalog = []modelSpec{
	{"qwen2.5-0.5b-instruct-q4_k_m", 491400032, "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db",
		"https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/main/qwen2.5-0.5b-instruct-q4_k_m.gguf"},
	{"qwen2.5-1.5b-instruct-q4_k_m", 1117320736, "6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e",
		"https://huggingface.co/Qwen/Qwen2.5-1.5B-Instruct-GGUF/resolve/main/qwen2.5-1.5b-instruct-q4_k_m.gguf"},
}

type localModel struct {
	modelSpec
	Status string `json:"status"`
}

type localModels struct {
	dir, bin    string
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	models      map[string]localModel
	jobs        sync.WaitGroup
	source      engineSource
	engine      engineSpec
	pending     installPlan
	busy        bool
	engineError string

	// A single CPU worker holds one model. The lease covers startup through
	// reading the response, including any time spent switching models.
	lease  chan struct{}
	worker *exec.Cmd
	done   chan struct{}
	loaded string
	socket string
	client *http.Client
}

func newLocal(dir string, specs []modelSpec) *localModels {
	return openLocal(dir, specs, officialEngines())
}

func openLocal(dir string, specs []modelSpec, source engineSource) *localModels {
	ctx, cancel := context.WithCancel(context.Background())
	l := &localModels{dir: filepath.Join(dir, "models"), source: source, ctx: ctx, cancel: cancel,
		models: map[string]localModel{}, lease: make(chan struct{}, 1)}
	l.restoreEngine()
	for _, m := range specs {
		l.models[m.ID] = localModel{m, "absent"}
	}
	// An interrupted download is never a model. Recheck completed files off
	// the startup path, so cloud requests and status remain available.
	l.mu.Lock()
	for _, m := range specs {
		os.Remove(l.path(m.ID) + ".part")
		if _, err := os.Stat(l.path(m.ID)); !os.IsNotExist(err) {
			l.models[m.ID] = localModel{m, "verifying"}
			l.jobs.Go(func() {
				f, err := os.Open(l.path(m.ID))
				if err == nil {
					err = checkedCopy(io.Discard, f, m)
					f.Close()
				}
				l.mu.Lock()
				l.models[m.ID] = localModel{m, modelStatus(err)}
				l.mu.Unlock()
			})
		}
	}
	l.mu.Unlock()
	return l
}

func (l *localModels) path(id string) string { return filepath.Join(l.dir, id+".gguf") }

func (l *localModels) list() []localModel {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]localModel, 0, len(l.models))
	for _, m := range l.models {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b localModel) int { return int(a.Size - b.Size) })
	return out
}

func (l *localModels) status(id string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.models[id].Status
}
func (l *localModels) ready(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.bin != "" && l.models[id].Status == "installed"
}

func modelStatus(err error) string {
	if errors.Is(err, syscall.ENOSPC) {
		return "no_space"
	}
	if err != nil {
		return "failed"
	}
	return "installed"
}

func checkedCopy(dst io.Writer, src io.Reader, m modelSpec) error {
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, sum), io.LimitReader(src, m.Size+1))
	if err != nil {
		return err
	}
	if n != m.Size || hex.EncodeToString(sum.Sum(nil)) != m.SHA256 {
		return errors.New("unexpected size or SHA-256")
	}
	return nil
}

func (l *localModels) download(ctx context.Context, m modelSpec) error {
	return downloadFile(ctx, m, l.path(m.ID))
}

func downloadResponse(ctx context.Context, url string) (*http.Response, error) {
	client := &http.Client{Timeout: time.Hour, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || r.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, errors.New("unexpected download response")
	}
	return resp, nil
}

func downloadFile(ctx context.Context, m modelSpec, path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := checkSpace(dir, m.Size); err != nil {
		return err
	}
	resp, err := downloadResponse(ctx, m.URL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength != m.Size {
		return errors.New("unexpected download size")
	}
	tmp, err := os.OpenFile(path+".part", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = checkedCopy(tmp, resp.Body, m)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return os.Rename(tmp.Name(), path)
}

func (s *Projects) removeLocal(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.accounts {
		uses := func(f Feature) bool { return f.Provider == "local" && (id == "" || f.Model == id) }
		if uses(a.v1) || slices.ContainsFunc(a.project.routes(), uses) {
			return errAssigned
		}
	}
	l := s.local
	select {
	case l.lease <- struct{}{}:
		defer func() { <-l.lease }()
	default:
		return errBusy
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy {
		return errBusy
	}
	l.pending = installPlan{}
	if id == "" {
		if l.bin == "" {
			return errEngine
		}
		l.stop()
		if err := os.Remove(l.bin); err != nil && !os.IsNotExist(err) {
			return err
		}
		l.engine, l.bin, l.engineError = engineSpec{}, "", ""
		return os.Remove(filepath.Join(l.dir, "engine.json"))
	}
	m, ok := l.models[id]
	if !ok || m.Status == "installing" || m.Status == "verifying" {
		return errors.New("model unavailable")
	}
	if id == l.loaded {
		l.stop()
	}
	if err := os.Remove(l.path(id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	m.Status = "absent"
	l.models[id] = m
	return nil
}

func (l *localModels) close() {
	l.mu.Lock()
	l.cancel()
	l.mu.Unlock()
	l.jobs.Wait()
	l.lease <- struct{}{}
	l.stop()
	<-l.lease
}

func (l *localModels) stop() {
	if l.worker != nil {
		l.worker.Process.Kill()
		<-l.done
		l.worker = nil
		l.client.CloseIdleConnections()
		os.Remove(l.socket)
		l.loaded = ""
	}
}

// Caller owns the lease. The private Unix socket has no TCP listener or proxy.
func (l *localModels) runtime(ctx context.Context, id string) (*http.Client, error) {
	if !l.ready(id) || l.ctx.Err() != nil {
		return nil, errUnreachable
	}
	if l.loaded == id {
		select {
		case <-l.done:
		default:
			return l.client, nil
		}
	}
	l.stop()
	f, err := verifiedEngine(l.bin, l.engine)
	if err != nil {
		l.mu.Lock()
		l.bin, l.engine, l.engineError = "", engineSpec{}, "verification"
		l.mu.Unlock()
		return nil, errUnreachable
	}
	defer f.Close()
	return l.startWorker(ctx, id, f)
}

func (l *localModels) startWorker(ctx context.Context, id string, f *os.File) (*http.Client, error) {
	socket := filepath.Join(l.dir, "llama.sock")
	l.socket = socket
	os.Remove(socket)
	cmd := engineCommand(l.ctx, f, "--host", socket, "--model", l.path(id), "--alias", id,
		"--offline", "--no-webui", "--log-disable", "--ctx-size", "8192", "--parallel", "1")
	if err := cmd.Start(); err != nil {
		return nil, errUnreachable
	}
	l.worker = cmd
	l.done = make(chan struct{})
	go func() { cmd.Wait(); close(l.done) }()
	l.client = newClient()
	l.client.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			l.stop()
			return nil, failure(ctx.Err())
		case <-l.done:
			l.stop()
			return nil, errUnreachable
		case <-ticker.C:
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://localhost/health", nil)
			resp, err := l.client.Do(req)
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == 200 {
					l.loaded = id
					return l.client, nil
				}
			}
		}
	}
}
