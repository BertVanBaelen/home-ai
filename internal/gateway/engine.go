package gateway

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"debug/elf"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// The release build pins a public key, never a download URL or key from /data.
// An unconfigured development build can still serve cloud projects and v1.
var enginePublicKey string

type engineSource struct {
	arch, refs, releases string
	public               ed25519.PublicKey
	probe                func(context.Context, *os.File, string) error
}

func officialEngines() engineSource {
	src := engineSource{
		arch: runtime.GOARCH, probe: probeEngine,
		refs:     "https://api.github.com/repos/BertVanBaelen/home-ai/git/matching-refs/tags/engine-v1-",
		releases: "https://github.com/BertVanBaelen/home-ai/releases/download",
	}
	if runtime.GOOS == "linux" && (src.arch == "amd64" || src.arch == "arm64") {
		der, err := base64.StdEncoding.DecodeString(enginePublicKey)
		if err == nil {
			key, _ := x509.ParsePKIXPublicKey(der)
			src.public, _ = key.(ed25519.PublicKey)
		}
	}
	return src
}

type signedEngine struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}

type engineSpec struct {
	Format  int    `json:"format"`
	Build   int64  `json:"build"`
	Arch    string `json:"arch"`
	Version string `json:"version"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

var engineVersion = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)
var partialEngine = regexp.MustCompile(`^llama-server-[0-9]+\.part$`)
var errEngine = errors.New("no verified engine")

func (src engineSource) verify(doc signedEngine) (engineSpec, error) {
	var m engineSpec
	if len(src.public) != ed25519.PublicKeySize || !ed25519.Verify(src.public, doc.Payload, doc.Signature) ||
		json.Unmarshal(doc.Payload, &m) != nil || m.Format != 1 || m.Build <= 0 || m.Arch != src.arch ||
		!engineVersion.MatchString(m.Version) || m.Size <= 0 || m.Size > 256<<20 || len(m.SHA256) != 64 {
		return engineSpec{}, errEngine
	}
	if _, err := hex.DecodeString(m.SHA256); err != nil {
		return engineSpec{}, errEngine
	}
	return m, nil
}

func (src engineSource) asset(build int64) string {
	return fmt.Sprintf("%s/engine-v1-%d/llama-server-linux-%s", src.releases, build, src.arch)
}

func readDocument(r io.Reader, limit int64, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(raw)) > limit || json.Unmarshal(raw, dst) != nil {
		return errEngine
	}
	return nil
}

func fetchDocument(ctx context.Context, url string, limit int64, dst any) error {
	resp, err := downloadResponse(ctx, url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return readDocument(resp.Body, limit, dst)
}

// Tag discovery is only a hint. The signed record binds the selected build,
// protocol, CPU architecture, size and digest, including during offline startup.
func (src engineSource) latest(ctx context.Context) (engineSpec, signedEngine, error) {
	var refs []struct{ Ref string }
	var doc signedEngine
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if len(src.public) != ed25519.PublicKeySize || fetchDocument(ctx, src.refs, 1<<20, &refs) != nil {
		return engineSpec{}, doc, errEngine
	}
	var build int64
	for _, ref := range refs {
		if suffix, ok := strings.CutPrefix(ref.Ref, "refs/tags/engine-v1-"); ok {
			if n, err := strconv.ParseInt(suffix, 10, 64); err == nil && n > build {
				build = n
			}
		}
	}
	if build == 0 || fetchDocument(ctx, src.asset(build)+".json", 8192, &doc) != nil {
		return engineSpec{}, doc, errEngine
	}
	m, err := src.verify(doc)
	if err != nil || m.Build != build {
		return engineSpec{}, doc, errEngine
	}
	return m, doc, nil
}

func (l *localModels) enginePath(m engineSpec) string {
	return filepath.Join(l.dir, "llama-server-"+strconv.FormatInt(m.Build, 10))
}

func (l *localModels) restoreEngine() {
	// Reclaim interrupted transfers before any future free-space check,
	// including partials from builds no longer offered by the feed.
	entries, err := os.ReadDir(l.dir)
	if err != nil && !os.IsNotExist(err) {
		l.engineError = "verification"
		return
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && partialEngine.MatchString(entry.Name()) {
			if err := os.Remove(filepath.Join(l.dir, entry.Name())); err != nil {
				l.engineError = "cleanup"
			}
		}
	}
	f, err := os.Open(filepath.Join(l.dir, "engine.json"))
	if os.IsNotExist(err) {
		return
	}
	l.engineError = "verification"
	if err != nil {
		return
	}
	defer f.Close()
	var doc signedEngine
	if readDocument(f, 8192, &doc) != nil {
		return
	}
	m, err := l.source.verify(doc)
	if err != nil {
		return
	}
	file, err := verifiedEngine(l.enginePath(m), m)
	if err != nil {
		return
	}
	defer file.Close()
	if l.source.probe(l.ctx, file, m.Version) != nil {
		return
	}
	l.engine, l.bin, l.engineError = m, l.enginePath(m), ""
}

func verifiedEngine(path string, m engineSpec) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != m.Size {
		return nil, errEngine
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if err = checkedCopy(io.Discard, f, modelSpec{Size: m.Size, SHA256: m.SHA256}); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// The Linux child inherits exactly the descriptor checked above, not a path
// that can be swapped after the check. Do not inherit server configuration.
func engineCommand(ctx context.Context, f *os.File, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3", args...)
	cmd.ExtraFiles = []*os.File{f}
	cmd.Env = []string{"HOME=/tmp"}
	return cmd
}

func probeEngine(ctx context.Context, file *os.File, version string) error {
	obj, err := elf.NewFile(file)
	if err != nil {
		return err
	}
	obj.Close()
	if obj.Class != elf.ELFCLASS64 || obj.Machine != map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[runtime.GOARCH] {
		return errEngine
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := file.Chmod(0500); err != nil {
		return err
	}
	banner, err := engineCommand(ctx, file, "--version").CombinedOutput()
	if err != nil || !strings.Contains(string(banner), "version: "+version+" (") {
		return errEngine
	}
	return nil
}

func (l *localModels) installEngine(m engineSpec, doc signedEngine) error {
	path := l.enginePath(m)
	spec := modelSpec{Size: m.Size, SHA256: m.SHA256, URL: l.source.asset(m.Build)}
	if err := downloadFile(l.ctx, spec, path); err != nil {
		return err
	}
	// Only a checked, native executable that starts in this container may
	// replace the current one. No worker lease is held during the download.
	activated := false
	defer func() {
		if !activated {
			os.Remove(path)
		}
	}()
	file, err := verifiedEngine(path, m)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := l.source.probe(l.ctx, file, m.Version); err != nil {
		return err
	}
	select {
	case l.lease <- struct{}{}:
		defer func() { <-l.lease }()
	default:
		return errBusy
	}
	// Keep the previous installation until each installed model can generate
	// a token on the private socket. A healthy /health alone is not sufficient.
	if l.bin != "" {
		ctx, cancel := context.WithTimeout(l.ctx, callTimeout)
		defer cancel()
		for _, model := range l.list() {
			if model.Status == "verifying" {
				return errBusy
			}
			if model.Status != "installed" {
				continue
			}
			l.stop()
			client, err := l.startWorker(ctx, model.ID, file)
			if err == nil {
				probe := Provider{BaseURL: "http://localhost/v1", Client: client}
				body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"1"}],"max_tokens":1}`, model.ID)
				_, _, err = probe.complete(ctx, []byte(body))
			}
			l.stop()
			if err != nil {
				return err
			}
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.ctx.Err(); err != nil {
		return err
	}
	if err := writePrivate(filepath.Join(l.dir, "engine.json"), "engine-*.tmp", doc); err != nil {
		return err
	}
	activated = true
	l.stop()
	if l.bin != "" && l.bin != path {
		os.Remove(l.bin)
	}
	l.engine, l.bin = m, path
	return nil
}
