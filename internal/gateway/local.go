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
	dir, bin string
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	models   map[string]localModel
	jobs     sync.WaitGroup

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
	ctx, cancel := context.WithCancel(context.Background())
	l := &localModels{dir: filepath.Join(dir, "models"), bin: "llama-server", ctx: ctx, cancel: cancel,
		models: map[string]localModel{}, lease: make(chan struct{}, 1)}
	for _, m := range specs {
		l.models[m.ID] = localModel{m, "absent"}
	}
	// An interrupted download is never a model. Recheck completed files off
	// the startup path, so cloud requests and status remain available.
	l.mu.Lock()
	for _, m := range specs {
		os.Remove(l.path(m.ID) + ".part")
		if _, err := os.Stat(l.path(m.ID)); !os.IsNotExist(err) {
			l.start(m, true)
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
func (l *localModels) ready(id string) bool { return l.status(id) == "installed" }

func (l *localModels) install(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	m, ok := l.models[id]
	if !ok || l.ctx.Err() != nil || m.Status == "installed" || m.Status == "verifying" || m.Status == "installing" {
		return errors.New("model unavailable")
	}
	l.start(m.modelSpec, false)
	return nil
}

func (l *localModels) start(m modelSpec, verify bool) {
	status := "installing"
	if verify {
		status = "verifying"
	}
	l.models[m.ID] = localModel{m, status}
	l.jobs.Go(func() {
		var err error
		if verify {
			var f *os.File
			f, err = os.Open(l.path(m.ID))
			if err == nil {
				err = checkedCopy(io.Discard, f, m)
				f.Close()
			}
		} else {
			err = l.download(l.ctx, m)
		}
		status := "installed"
		if errors.Is(err, syscall.ENOSPC) {
			status = "no_space"
		} else if err != nil {
			status = "failed"
		}
		l.mu.Lock()
		l.models[m.ID] = localModel{m, status}
		l.mu.Unlock()
	})
}

func checkedCopy(dst io.Writer, src io.Reader, m modelSpec) error {
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, sum), io.LimitReader(src, m.Size+1))
	if err != nil {
		return err
	}
	if n != m.Size || hex.EncodeToString(sum.Sum(nil)) != m.SHA256 {
		return errors.New("invalid model file")
	}
	return nil
}

func (l *localModels) download(ctx context.Context, m modelSpec) error {
	if err := os.MkdirAll(l.dir, 0700); err != nil {
		return err
	}
	if err := checkSpace(l.dir, m.Size); err != nil {
		return err
	}
	client := &http.Client{Timeout: time.Hour, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || r.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, "GET", m.URL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength >= 0 && resp.ContentLength != m.Size {
		return errors.New("unexpected model response")
	}
	path := l.path(m.ID)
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

func (s *Projects) removeModel(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.accounts {
		uses := func(f Feature) bool { return f.Provider == "local" && f.Model == id }
		if uses(a.v1) || slices.ContainsFunc(a.project.routes(), uses) {
			return errors.New("model in use")
		}
	}
	l := s.local
	select {
	case l.lease <- struct{}{}:
		defer func() { <-l.lease }()
	default:
		return errors.New("local runtime busy")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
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
	socket := filepath.Join(l.dir, "llama.sock")
	l.socket = socket
	os.Remove(socket)
	cmd := exec.CommandContext(l.ctx, l.bin, "--host", socket, "--model", l.path(id), "--alias", id,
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
