package gateway

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalModelUnavailableRevoke(t *testing.T) {
	s := projectStore(t, Config{})
	p := Project{ID: "demo", DailyLimit: 5, Root: &Feature{Provider: "local", Model: catalog[0].ID, Kind: KindChat, Allowed: true}}
	secret := randomSecret()
	s.data.Projects = []Project{p}
	s.data.Hashes[p.ID] = sha256.Sum256([]byte(secret))
	if err := writePrivate(s.path, "fixture-*", s.data); err != nil {
		t.Fatal(err)
	}
	reloaded, err := OpenProjects(s.path, Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	p.Root.Allowed = false
	if err := reloaded.put(p); err != nil {
		t.Fatalf("revocation failed: %v", err)
	}
	g := rig{h: reloaded.Handler(NewLimiter(filepath.Join(t.TempDir(), "limit"), time.Now), slog.Default())}
	if code, _ := g.do("POST", "/v2/chat", secret, `{"message":"hello"}`); code != 403 {
		t.Fatal(code)
	}
	enable := *p.Root
	enable.Allowed = true
	p.Root = &enable
	if err := reloaded.put(p); err == nil {
		t.Fatal("enabled a missing model")
	}
}

func TestLocalModels(t *testing.T) {
	const weights = "GGUF-small-fixture"
	var cloud atomic.Int32
	stub := testProvider(t, func(w http.ResponseWriter, r *http.Request) { cloud.Add(1); io.WriteString(w, pick("1")) })
	dl := httptest.NewServer(reply(weights))
	defer dl.Close()
	m := modelSpec{ID: "tiny", Size: int64(len(weights)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(weights))), URL: dl.URL}
	s := projectStore(t, Config{Provider: "custom", BaseURL: stub.BaseURL, Model: "external"})
	feed := testFeed(t)
	s.local = openLocal(filepath.Dir(s.path), []modelSpec{m}, feed.source)
	defer s.local.close()
	l := NewLimiter(filepath.Join(t.TempDir(), "limit"), time.Now)
	ui := s.UI(l, testAddress)
	project := Project{ID: "test", DailyLimit: 5, Root: &Feature{Kind: KindChat, Provider: "local", Model: "tiny", Allowed: true}}
	if _, err := s.create(project); err == nil {
		t.Fatal("assigned absent model")
	}
	bad := m
	bad.SHA256 = strings.Repeat("0", 64)
	if err := s.local.download(t.Context(), bad); err == nil {
		t.Fatal("wrong checksum accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.local.download(ctx, m); err == nil {
		t.Fatal("canceled download activated")
	}
	if _, err := os.Stat(s.local.path(m.ID)); !os.IsNotExist(err) {
		t.Fatal("partial model installed")
	}
	if w := adminPost(ui, "install", s.token, `{"id":"another"}`); w.Code == 200 {
		t.Fatal("unknown model allowed")
	}
	plan := preview(t, ui, s.token, m.ID)
	confirm(t, ui, s.token, plan)
	s.local.jobs.Wait()
	if !s.local.ready("tiny") {
		t.Fatal("verified model not ready")
	}
	secret, err := s.create(project)
	if err != nil {
		t.Fatal(err)
	}
	if w := adminPost(ui, "remove", s.token, `{"id":"tiny"}`); w.Code == 200 {
		t.Fatal("assigned model removed")
	}
	if w := adminPost(ui, "remove_engine", s.token, `{}`); w.Code == 200 {
		t.Fatal("assigned engine removed")
	}
	restart := openLocal(filepath.Dir(s.path), []modelSpec{m}, feed.source)
	restart.jobs.Wait()
	if !restart.ready(m.ID) {
		t.Fatal("did not recover completed install")
	}
	restart.close()
	if err := os.WriteFile(s.local.bin, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	g := rig{h: s.Handler(l, slog.Default())}
	if code, _ := g.do("POST", "/v2/chat", secret, `{"message":"local only"}`); code != 502 || cloud.Load() != 0 {
		t.Fatalf("runtime missing: status %d, cloud %d", code, cloud.Load())
	}
	project.Root = &Feature{Kind: KindChat, Provider: "custom", Model: "external"}
	if err := s.put(project); err != nil {
		t.Fatal(err)
	}
	if w := adminPost(ui, "remove", s.token, `{"id":"tiny"}`); w.Code != 200 || s.local.ready("tiny") {
		t.Fatal("unused model not removed")
	}
	if err := os.WriteFile(s.local.path("tiny"), []byte(strings.Repeat("x", len(weights))), 0600); err != nil {
		t.Fatal(err)
	}
	broken := openLocal(filepath.Dir(s.path), []modelSpec{m}, feed.source)
	defer broken.close()
	broken.jobs.Wait()
	if broken.ready(m.ID) {
		t.Fatal("corrupt model became available after restart")
	}
}
