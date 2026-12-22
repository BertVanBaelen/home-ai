package gateway

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestScopedRoutes(t *testing.T) {
	var calls atomic.Int32
	stub := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != "sorter" {
			t.Error("wrong model")
		}
		io.WriteString(w, pick("1"))
	})
	s := projectStore(t, Config{Provider: "custom", BaseURL: stub.BaseURL, Model: "old"})
	p := Project{ID: "app", Profile: "saldo-categorise", DailyLimit: 5, Default: "sort", Features: []Feature{
		{ID: "sort", Kind: KindChoose, Allowed: true, Provider: "custom", Model: "sorter"},
		{ID: "bot", Kind: KindChat, Provider: "custom", Model: "bot"},
	}}
	secret, err := s.create(p)
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.create(Project{ID: "other", DailyLimit: 3, Root: &Feature{Kind: KindChat, Allowed: true, Provider: "custom", Model: "another"}})
	if err != nil {
		t.Fatal(err)
	}
	g := rig{h: s.Handler(NewLimiter(filepath.Join(t.TempDir(), "cap"), time.Now), slog.Default())}
	valid := chooseJSON(t, nil)
	for _, tc := range []struct {
		path, token, body string
		code              int
	}{
		{"/v1/choose", secret, valid, 403},
		{"/v2/choose", other, `{"feature":"sort",` + valid[1:], 403},
		{"/v2/choose", secret, `{"feature":"absent",` + valid[1:], 403},
		{"/v2/choose", secret, `{"feature":null,` + valid[1:], 400},
		{"/v2/choose", secret, `{"feature":"",` + valid[1:], 400},
		{"/v2/choose", secret, `{"model":"bot",` + valid[1:], 400},
		{"/v2/chat", secret, `{"feature":"bot","message":"x"}`, 403},
		{"/v2/chat", secret, `{"message":"x"}`, 403},
		{"/v2/chat", other, `{"message":"x","system":"test"}`, 400},
		{"/v2/chat", other, `{"message":"x","project":"app"}`, 400},
		{"/v2/chat", other, `{"message":"` + strings.Repeat("a", 4097) + `"}`, 400},
		{"/v2/chat", other, `{"message":" "}`, 400},
		{"/api/test", other, `{}`, 404},
	} {
		if code, _ := g.do("POST", tc.path, tc.token, tc.body); code != tc.code {
			t.Errorf("%s got %d want %d", tc.path, code, tc.code)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid route reached provider")
	}
	for _, body := range []string{valid, `{"feature":"sort",` + valid[1:]} {
		if code, response := g.do("POST", "/v2/choose", secret, body); code != 200 || response != `{"choice":"1"}` {
			t.Fatalf("choose %d %s", code, response)
		}
	}
	p.Features[0].Allowed = false
	if err := s.put(p); err != nil {
		t.Fatal(err)
	}
	reloaded, err := OpenProjects(s.path, s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	g.h = reloaded.Handler(NewLimiter(filepath.Join(t.TempDir(), "cap"), time.Now), slog.Default())
	if code, _ := g.do("POST", "/v2/choose", secret, valid); code != 403 || calls.Load() != 2 {
		t.Fatal("revocation did not stick")
	}
}

func TestChatIsolation(t *testing.T) {
	stub := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 1 || req.Messages[0].Role != "user" {
			t.Error("unexpected chat context")
			w.WriteHeader(400)
			return
		}
		switch req.Messages[0].Content {
		case "fail":
			w.WriteHeader(500)
		case "long":
			io.WriteString(w, completion(strings.Repeat("x", 8193)))
		default:
			io.WriteString(w, completion(req.Model+": "+req.Messages[0].Content))
		}
	})
	s := projectStore(t, Config{Provider: "custom", BaseURL: stub.BaseURL, Model: "original"})
	secret, err := s.create(Project{ID: "app", DailyLimit: 5, Default: "sort", Profile: "saldo-categorise", Features: []Feature{
		{ID: "sort", Kind: KindChoose, Provider: "custom", Model: "one"},
		{ID: "bot", Kind: KindChat, Allowed: true, Provider: "custom", Model: "two"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	l := NewLimiter(filepath.Join(t.TempDir(), "limit"), time.Now)
	g := rig{h: s.Handler(l, slog.Default())}
	ui := s.UI(l, testAddress)
	for _, tc := range []struct{ body, want string }{
		{`{"id":"app","message":"private-test"}`, "one: private-test"},
		{`{"id":"app","feature":"bot","message":"other"}`, "two: other"},
	} {
		if w := adminPost(ui, "test", s.token, tc.body); w.Code != 200 || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("testchat %d %s", w.Code, w.Body)
		}
	}
	if code, body := g.do("POST", "/v2/chat", secret, `{"feature":"bot","message":"private-app"}`); code != 200 || body != `{"reply":"two: private-app"}` {
		t.Fatalf("%d %s", code, body)
	}
	_, raw := uiGet(ui, "/api/log?client=app")
	var data pageData
	if json.Unmarshal([]byte(raw), &data) != nil || len(data.Entries) != 1 || data.Stats.CallsToday != 3 || strings.Contains(raw, "private-") || !strings.Contains(raw, `"feature":"bot"`) || data.Entries[0].Model != "custom/two" {
		t.Fatalf("log: %s", raw)
	}
	for _, msg := range []string{"fail", "long"} {
		if code, _ := g.do("POST", "/v2/chat", secret, `{"feature":"bot","message":"`+msg+`"}`); code != 502 {
			t.Errorf("failure became %d", code)
		}
	}
	if w := adminPost(ui, "test", s.token, `{"id":"app","message":"last"}`); w.Code != 429 {
		t.Fatal("test bypassed daily limit")
	}
}
