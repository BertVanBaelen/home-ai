package gateway

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Only the external feed and the native Linux version probe are simulated.
type fixtureFeed struct {
	source                     engineSource
	build                      atomic.Int64
	fault                      atomic.Value
	requests, binaries, probes atomic.Int32
}

func testFeed(t *testing.T) *fixtureFeed {
	return workerFeed(t, "amd64", "")
}

func workerFeed(t *testing.T, platform, program string) *fixtureFeed {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixtureFeed{}
	f.build.Store(1)
	f.fault.Store("")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		n := f.build.Load()
		binary := fmt.Sprintf("linux worker %d", n)
		if program != "" {
			binary = program
		}
		fault := f.fault.Load().(string)
		path := fmt.Sprintf("/engine-v1-%d/llama-server-linux-%s", n, platform)
		switch r.URL.Path {
		case "/refs":
			fmt.Fprintf(w, `[{"ref":"refs/tags/v9"},{"ref":"refs/tags/engine-v1-%d"},{"ref":"refs/tags/engine-v1-1"}]`, n)
		case path + ".json":
			arch := platform
			if fault == "arch" {
				arch = "arm64"
			}
			if fault == "build" {
				n++
			}
			payload := []byte(fmt.Sprintf(`{"format":1,"version":"1.2.0","build":%d,"arch":"%s","size":%d,"sha256":"%x"}`, n, arch, len(binary), sha256.Sum256([]byte(binary))))
			sig := ed25519.Sign(key, payload)
			if fault == "signature" {
				sig[0] ^= 1
			}
			json.NewEncoder(w).Encode(map[string][]byte{"payload": payload, "signature": sig})
		case path:
			f.binaries.Add(1)
			switch fault {
			case "short":
				binary = binary[1:]
			case "digest":
				binary = strings.Repeat("x", len(binary))
			case "http":
				w.WriteHeader(503)
				return
			}
			io.WriteString(w, binary)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	f.source = engineSource{arch: platform, public: pub, refs: server.URL + "/refs", releases: server.URL, probe: func(ctx context.Context, file *os.File, version string) error {
		f.probes.Add(1)
		if f.fault.Load() == "probe" {
			return errors.New("incompatible engine")
		}
		return nil
	}}
	return f
}

func preview(t *testing.T, h http.Handler, token, id string) installPlan {
	t.Helper()
	w := adminPost(h, "plan", token, fmt.Sprintf(`{"id":%q}`, id))
	var plan installPlan
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil || plan.Confirm == "" || plan.ID != id {
		t.Fatalf("preview: %d %s", w.Code, w.Body)
	}
	return plan
}

func confirm(t *testing.T, h http.Handler, token string, p installPlan) {
	t.Helper()
	w := adminPost(h, "install", token, fmt.Sprintf(`{"id":%q,"confirm":%q}`, p.ID, p.Confirm))
	if w.Code != 200 {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
}

func engineStore(t *testing.T, feed *fixtureFeed, models ...modelSpec) (*Projects, http.Handler) {
	t.Helper()
	s := projectStore(t, Config{})
	s.local.close()
	s.local = openLocal(filepath.Dir(s.path), models, feed.source)
	t.Cleanup(s.Close)
	return s, s.UI(NewLimiter(filepath.Join(t.TempDir(), "limit"), time.Now), testAddress)
}

func TestEngineConsentAndReuse(t *testing.T) {
	f := testFeed(t)
	var downloads atomic.Int32
	dl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		io.WriteString(w, "GGUF")
	}))
	defer dl.Close()
	first := modelSpec{"small", 4, fmt.Sprintf("%x", sha256.Sum256([]byte("GGUF"))), dl.URL}
	second := first
	second.ID = "second"
	s, h := engineStore(t, f, first, second)
	uiGet(h, "/api/state")
	if w := adminPost(h, "install", s.token, `{"id":"small"}`); w.Code == 200 || f.requests.Load() != 0 {
		t.Fatal("download without confirmation")
	}
	p := preview(t, h, s.token, "small")
	if p.Arch != "amd64" || p.Version != "1.2.0" || p.EngineSize != 14 || p.Total != 18 || f.binaries.Load() != 0 || downloads.Load() != 0 {
		t.Fatalf("wrong preview or early download: %+v", p)
	}
	if w := adminPost(h, "install", s.token, fmt.Sprintf(`{"id":"second","confirm":%q}`, p.Confirm)); w.Code == 200 {
		t.Fatal("consent applied to a different model")
	}
	confirm(t, h, s.token, p)
	s.local.jobs.Wait()
	if !s.local.ready("small") || downloads.Load() != 1 || f.binaries.Load() != 1 {
		t.Fatal("first installation did not install both components")
	}
	before := f.requests.Load()
	p = preview(t, h, s.token, "second")
	if p.Total != 4 || p.EngineSize != 0 {
		t.Fatalf("expected only model bytes: %+v", p)
	}
	confirm(t, h, s.token, p)
	s.local.jobs.Wait()
	restart := openLocal(filepath.Dir(s.path), []modelSpec{first, second}, f.source)
	defer restart.close()
	restart.jobs.Wait()
	if !restart.ready("small") || !restart.ready("second") || f.requests.Load() != before || downloads.Load() != 2 {
		t.Fatal("reuse or offline restart contacted the engine feed or lost a model")
	}
}

func TestEngineTrustAndUpdate(t *testing.T) {
	f := testFeed(t)
	s, h := engineStore(t, f)
	for _, fault := range []string{"arch", "signature", "build"} {
		f.fault.Store(fault)
		if w := adminPost(h, "plan", s.token, `{}`); w.Code == 200 || f.binaries.Load() != 0 {
			t.Fatalf("accepted %s", fault)
		}
	}
	f.fault.Store("")
	confirm(t, h, s.token, preview(t, h, s.token, ""))
	s.local.jobs.Wait()
	original := s.local.bin
	f.build.Store(2)
	for _, fault := range []string{"short", "http", "digest", "probe"} {
		f.fault.Store(fault)
		confirm(t, h, s.token, preview(t, h, s.token, ""))
		s.local.jobs.Wait()
		data, err := os.ReadFile(original)
		if err != nil || string(data) != "linux worker 1" || s.local.bin != original || s.local.engineView().Build != 1 || s.local.engineView().Error == "" {
			t.Fatalf("failed %s update lost the previous installation or did not report error", fault)
		}
	}
	if f.probes.Load() != 2 {
		t.Fatalf("unchecked file reached the version probe: %d probes", f.probes.Load())
	}
	f.fault.Store("")
	s.local.lease <- struct{}{}
	defer func() {
		select {
		case <-s.local.lease:
		default:
		}
	}()
	if w := adminPost(h, "remove_engine", s.token, `{}`); w.Code == 200 {
		t.Fatal("removed active engine")
	}
	confirm(t, h, s.token, preview(t, h, s.token, ""))
	s.local.jobs.Wait()
	if e := s.local.engineView(); e.Build != 1 || e.Error != "busy" {
		t.Fatalf("update interrupted active inference: %+v", e)
	}
	<-s.local.lease
	partial := filepath.Join(s.local.dir, "llama-server-2.part")
	if err := os.WriteFile(partial, []byte("interrupted"), 0600); err != nil {
		t.Fatal(err)
	}
	s.local.close()
	s.local = openLocal(filepath.Dir(s.path), nil, f.source)
	if _, err := os.Stat(partial); !os.IsNotExist(err) {
		t.Fatal("interrupted engine still consumes free space before retry")
	}
	confirm(t, h, s.token, preview(t, h, s.token, ""))
	s.local.jobs.Wait()
	if s.local.engineView().Build != 2 || s.local.bin == original {
		t.Fatal("upgrade not activated")
	}

	if _, err := os.Stat(original); !os.IsNotExist(err) {
		t.Fatal("old executable retained")
	}
	if w := adminPost(h, "remove_engine", s.token, `{}`); w.Code != 200 || s.local.engineView().Build != 0 {
		t.Fatal("unused engine not removed")
	}
}

func TestEnginePublication(t *testing.T) {
	python, err := exec.LookPath("python")
	if err != nil {
		python, err = exec.LookPath("python3")
	}
	if _, opensslErr := exec.LookPath("openssl"); err != nil || opensslErr != nil {
		t.Skip("publishing tools unavailable")
	}
	dir := t.TempDir()
	pub, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	privDER, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	for arch, machine := range map[string]byte{"amd64": 62, "arm64": 183} {
		build := filepath.Join(dir, "dist", "engine-"+arch)
		if err := os.MkdirAll(build, 0700); err != nil {
			t.Fatal(err)
		}
		header := make([]byte, 64)
		copy(header, "\x7fELF\x02\x01")
		header[18] = machine
		for name, contents := range map[string][]byte{"llama-server": header, "version.txt": []byte("version: 1.2.0 (build 1, commit test)\n"), "LICENSE.txt": []byte("fixture notice")} {
			if err := os.WriteFile(filepath.Join(build, name), contents, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	signer, err := filepath.Abs("../../engine/sign.py")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, signer)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "ENGINE_SIGNING_KEY="+string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})),
		"ENGINE_PUBLIC_KEY="+base64.StdEncoding.EncodeToString(pubDER), "GITHUB_RUN_NUMBER=42")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("signer: %v %s", err, out)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		src := engineSource{arch: arch, public: pub}
		path := filepath.Join(dir, "release", filepath.Base(src.asset(42)))
		raw, err := os.ReadFile(path + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var doc signedEngine
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		m, err := src.verify(doc)
		if err != nil || m.Build != 42 || m.Version != "1.2.0" {
			t.Fatalf("signed %s: %v, %+v", arch, err, m)
		}
		f, err := verifiedEngine(path, m)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}

func TestEngineMigration(t *testing.T) {
	f := testFeed(t)
	m := modelSpec{"saved", 4, fmt.Sprintf("%x", sha256.Sum256([]byte("GGUF"))), "https://invalid.invalid"}
	s, h := engineStore(t, f, m)
	if err := os.MkdirAll(s.local.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.local.path(m.ID), []byte("GGUF"), 0600); err != nil {
		t.Fatal(err)
	}
	s.local.close()
	s.local = openLocal(filepath.Dir(s.path), []modelSpec{m}, f.source)
	s.local.jobs.Wait()
	if s.local.ready(m.ID) || f.requests.Load() != 0 || s.local.status(m.ID) != "installed" {
		t.Fatal("existing GGUF activated without an engine or downloaded on startup")
	}
	p := preview(t, h, s.token, m.ID)
	if p.Total != 14 {
		t.Fatal("migration would download existing weights")
	}
	confirm(t, h, s.token, p)
	s.local.jobs.Wait()
	if !s.local.ready(m.ID) {
		t.Fatal("existing weights not recovered")
	}
	if err := os.WriteFile(s.local.bin, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	restart := openLocal(filepath.Dir(s.path), []modelSpec{m}, f.source)
	defer restart.close()
	restart.jobs.Wait()
	if restart.ready(m.ID) || f.probes.Load() != 1 {
		t.Fatal("corrupt worker reused or executed on restart")
	}
}
