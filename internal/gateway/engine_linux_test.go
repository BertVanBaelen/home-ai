package gateway

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Run a signed copy of this test binary as the offline worker. This exercises
// the actual Linux descriptor handoff and private socket, without llama weights.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("version: 1.2.0 (build 1, commit fixture)")
		return
	}
	if len(os.Args) > 2 && os.Args[1] == "--host" {
		exe, _ := os.Executable()
		if strings.HasSuffix(exe, "llama-server-2") {
			os.Exit(1) // The candidate supports --version but fails to load the model.
		}
		ln, err := net.Listen("unix", os.Args[2])
		if err != nil {
			panic(err)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
		mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
			if strings.HasSuffix(exe, "llama-server-3") {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			io.WriteString(w, `{"choices":[{"message":{"content":"offline"}}]}`)
		})
		panic(http.Serve(ln, mux))
	}
	os.Exit(m.Run())
}

func TestEngineSpaceBeforeDownload(t *testing.T) {
	f := testFeed(t)
	s, h := engineStore(t, f, modelSpec{ID: "oversized", Size: 1 << 60})
	plan := preview(t, h, s.token, "oversized")
	w := adminPost(h, "install", s.token, fmt.Sprintf(`{"id":"oversized","confirm":%q}`, plan.Confirm))
	s.local.jobs.Wait()
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"no_space"`) || f.binaries.Load() != 0 || s.local.engineView().Busy {
		t.Fatalf("insufficient space should reject both downloads: %d %s", w.Code, w.Body)
	}
}

func TestEngineLinuxOfflineWorker(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	f := workerFeed(t, runtime.GOARCH, string(data))
	f.source.probe = probeEngine
	weights := httptest.NewServer(reply("GGUF"))
	defer weights.Close()
	model := modelSpec{ID: "saved", Size: 4, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("GGUF"))), URL: weights.URL}
	s, h := engineStore(t, f, model)
	confirm(t, h, s.token, preview(t, h, s.token, "saved"))
	s.local.jobs.Wait()
	if !s.local.ready("saved") {
		t.Fatal("initial installation failed")
	}
	for _, build := range []int64{2, 3} {
		f.build.Store(build)
		confirm(t, h, s.token, preview(t, h, s.token, ""))
		s.local.jobs.Wait()
		if e := s.local.engineView(); e.Build != 1 || e.Error == "" {
			t.Errorf("unusable build %d replaced a working installation: %+v", build, e)
		}
	}
	s.local.close()
	if err := os.Chmod(s.local.bin, 0600); err != nil {
		t.Fatal(err)
	}
	requests := f.requests.Load()
	s.local = openLocal(filepath.Dir(s.path), []modelSpec{model}, f.source)
	s.local.jobs.Wait()
	p := Provider{Model: "saved", local: s.local, BaseURL: "http://localhost/v1"}
	if got, _, err := p.chat(t.Context(), "", "hello", nil); err != nil || got != "offline" || requests != f.requests.Load() {
		t.Fatalf("offline worker: %q, %v", got, err)
	}
	f.build.Store(4)
	confirm(t, h, s.token, preview(t, h, s.token, ""))
	s.local.jobs.Wait()
	if e := s.local.engineView(); e.Build != 4 || e.Error != "" {
		t.Fatalf("working upgrade not activated: %+v", e)
	}
}
