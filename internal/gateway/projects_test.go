package gateway

import (
	"crypto/sha256"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func projectStore(t *testing.T, cfg Config) *Projects {
	t.Helper()
	s, err := OpenProjects(filepath.Join(t.TempDir(), "projects.json"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func adminPost(h http.Handler, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/api/"+path, strings.NewReader(body))
	r.RemoteAddr = supervisor
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Home-AI", token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestProjectSettings(t *testing.T) {
	s := projectStore(t, Config{Provider: "openai", Model: "example", APIKey: testKey})
	p := Project{ID: "weather", DailyLimit: 5, Root: &Feature{Kind: KindChat, Provider: "openai", Model: "example"}}
	secret, err := s.create(p)
	if err != nil || len(secret) != 32 {
		t.Fatalf("create: %v", err)
	}
	if _, err = s.create(p); err == nil {
		t.Fatal("duplicate project accepted")
	}
	other := p
	other.ID = "Weather"
	if _, err = s.create(other); err == nil {
		t.Fatal("case-insensitive duplicate accepted")
	}
	raw, err := os.ReadFile(s.path)
	if err != nil || strings.Contains(string(raw), secret) || strings.Contains(string(raw), testKey) {
		t.Fatal("credentials copied")
	}
	restored, err := OpenProjects(s.path, s.cfg)
	if err != nil || restored.authenticate(secret) == nil {
		t.Fatalf("lost secret: %v", err)
	}
	cfg := s.cfg
	cfg.Clients = []Client{{Name: "old", Profile: "saldo-categorise", Secret: secret, DailyLimit: 1}}
	if _, err := OpenProjects(s.path, cfg); err == nil {
		t.Fatal("duplicate secret accepted")
	}
	s.path = filepath.Join(t.TempDir(), "missing", "state")
	if replacement, err := s.rotate("weather"); err == nil || replacement != "" || s.authenticate(secret) == nil {
		t.Fatal("failed write changed the secret")
	}
	p.DailyLimit = 25
	if err := s.put(p); err == nil || s.authenticate(secret).client.DailyLimit != 5 {
		t.Fatal("failed update became active")
	}
	replacement, err := restored.rotate("weather")
	if err != nil || len(replacement) != 32 || restored.authenticate(secret) != nil || restored.data.Hashes["weather"] != sha256.Sum256([]byte(replacement)) {
		t.Fatal("wrong rotation")
	}
}

func TestUIProjectAccess(t *testing.T) {
	s := projectStore(t, Config{Provider: "gemini", Model: "fixture", APIKey: testKey})
	ui := s.UI(NewLimiter(filepath.Join(t.TempDir(), "limit.json"), time.Now), testAddress)
	if w := uiDo(ui, "GET", "/api/state", "127.0.0.1:1234", nil); w.Code != 403 {
		t.Fatal("non-Supervisor access")
	}
	_, raw := uiGet(ui, "/api/state")
	var state struct{ Token string }
	if json.Unmarshal([]byte(raw), &state) != nil || state.Token == "" || strings.Contains(raw, testKey) {
		t.Fatal("management state")
	}
	const body = `{"id":"a","daily_limit":10,"root":{"kind":"chat","provider":"gemini","model":"fixture"}}`
	if w := adminPost(ui, "create", "", body); w.Code != 403 {
		t.Fatalf("missing CSRF token: %d", w.Code)
	}
	if w := uiDo(ui, "POST", "/api/create", supervisor, map[string]string{"Content-Type": "application/json", "Origin": "https://another.invalid", "Sec-Fetch-Site": "cross-site", "X-Home-AI": state.Token}); w.Code != 403 {
		t.Fatalf("cross origin: %d", w.Code)
	}
	w := adminPost(ui, "create", state.Token, body)
	var result struct{ Secret string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Secret) != 32 {
		t.Fatalf("create %d", w.Code)
	}
	_, raw = uiGet(ui, "/api/state")
	if strings.Contains(raw, result.Secret) || strings.Contains(raw, testKey) || strings.Contains(raw, "hashes") {
		t.Fatal("GET disclosed credentials")
	}
	if w := adminPost(ui, "provider", s.token, `{"provider":"gemini","action":"remove"}`); w.Code == 200 {
		t.Fatal("removed provider in use")
	}
	if w := adminPost(ui, "create", state.Token, body); w.Code != 403 {
		t.Fatal("stale form allowed")
	}
}

func TestProviderKeyCheck(t *testing.T) {
	p := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.Header.Get("Authorization") != "Bearer "+testKey {
			w.WriteHeader(401)
			return
		}
		io.WriteString(w, `{"data":[{"id":"example"}]}`)
	})
	if err := p.checkKey(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.APIKey = "invalid"
	if p.checkKey(t.Context()) == nil {
		t.Fatal("accepted invalid key")
	}
}

func TestLegacySplitLabelsNewCalls(t *testing.T) {
	stub := testProvider(t, reply(pick("1")))
	s := projectStore(t, Config{Provider: "custom", BaseURL: stub.BaseURL, Model: "same", Clients: []Client{{
		Name: "budget", Secret: testSecret, Profile: "saldo-categorise", DailyLimit: 3,
	}}})
	l := NewLimiter(filepath.Join(t.TempDir(), "limit"), time.Now)
	g := rig{h: s.Handler(l, slog.Default())}
	p := Project{ID: "budget", V1: "sort", Default: "bot", Features: []Feature{
		{ID: "sort", Kind: KindChoose, Provider: "custom", Model: "same"},
		{ID: "bot", Kind: KindChat, Provider: "custom", Model: "chat"},
	}}
	if err := s.put(p); err != nil {
		t.Fatal(err)
	}
	if code, _ := g.choose(chooseJSON(t, nil)); code != 200 {
		t.Fatal(code)
	}
	code, body := uiGet(s.UI(l, testAddress), "/api/log?client=budget")
	got := decodePage(t, code, body)
	if len(got.Entries) != 1 || got.Entries[0].Feature != "sort" || got.Entries[0].Model != "custom/same" {
		t.Errorf("wrong assignment in log: %s", body)
	}
}

func TestLegacyProjectRouting(t *testing.T) {
	models := make(chan string, 4)
	stub := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body struct{ Model string }
		if json.Unmarshal(raw, &body) != nil || !strings.Contains(string(raw), "vaste context") || !strings.Contains(string(raw), "response_format") {
			t.Error("missing context or choose schema")
		}
		models <- body.Model
		io.WriteString(w, pick("2"))
	})
	opts := writeOptions(t, `{"provider":"custom","model":"original","base_url":"`+stub.BaseURL+`","clients":[
		{"name":"budget","profile":"saldo-categorise","secret":"`+testSecret+`","context":"vaste context","daily_limit":3}]}`)
	cfg, err := LoadConfig(opts)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	limit := filepath.Join(dir, "limit.json")
	if err := NewLimiter(limit, time.Now).Take("budget", 3); err != nil {
		t.Fatal(err)
	}
	start := func() (*Projects, *rig) {
		store, err := OpenProjects(filepath.Join(dir, "projects.json"), cfg)
		if err != nil {
			t.Fatal(err)
		}
		return store, &rig{h: store.Handler(NewLimiter(limit, time.Now), slog.Default())}
	}
	store, g := start()
	check := func(model string, used int) {
		code, body := g.do("GET", "/v1/status", testSecret, "")
		var st struct {
			Contract                               int
			Client, Profile, Kind, Provider, Model string
			Enabled, Ready, LeavesNetwork          bool
			Limit                                  struct{ UsedToday, PerDay int }
		}
		if code != 200 || json.Unmarshal([]byte(body), &st) != nil || st.Contract != 1 || st.Client != "budget" || st.Profile != "saldo-categorise" ||
			st.Kind != "choose" || st.Provider != "custom" || st.Model != model || !st.Ready || !st.Enabled || st.LeavesNetwork || st.Limit.UsedToday != used || st.Limit.PerDay != 3 {
			t.Fatalf("status: %d %s", code, body)
		}
	}
	check("original", 1)
	err = store.put(Project{ID: "budget", Default: "bot", V1: "sort", Features: []Feature{
		{ID: "sort", Kind: "choose", Provider: "custom", Model: "next"},
		{ID: "bot", Kind: "chat", Provider: "custom", Model: "chat", Allowed: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	check("original", 1)
	body := chooseJSON(t, nil)
	if code, _ := g.choose(`{"feature":"bot",` + body[1:]); code != 400 {
		t.Fatalf("v1 accepts feature: %d", code)
	}
	choose := func(model string) {
		if code, ans := g.choose(body); code != 200 || ans != `{"choice":"2"}` {
			t.Fatalf("%d %s", code, ans)
		}
		if got := <-models; got != model {
			t.Fatalf("provider got %s, want %s", got, model)
		}
	}
	choose("original")
	_, g = start()
	check("next", 2)
	choose("next")
	_, g = start()
	if code, ans := g.choose(body); code != 429 || ans != `{"error":"daily_limit"}` {
		t.Fatalf("%d %s", code, ans)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "projects.json"))
	if err != nil || strings.Contains(string(raw), testSecret) || strings.Contains(string(raw), "vaste context") {
		t.Fatal("legacy credentials or context copied")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A mistyped cloud model ID is reported when saving, not at the first question.
func TestUnknownCloudModelWarns(t *testing.T) {
	real := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = real })
	list := `{"data":[{"id":"gpt-real"},{"id":"models/gemini-real"}]}`
	http.DefaultTransport = roundTrip(func(*http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		io.WriteString(w, list)
		return w.Result(), nil
	})
	s := projectStore(t, Config{})
	d := s.data
	d.Keys = map[string]string{"openai": testKey, "gemini": testKey}
	if err := s.publish(d); err != nil {
		t.Fatal(err)
	}
	ui := s.UI(NewLimiter(filepath.Join(t.TempDir(), "limit"), time.Now), testAddress)
	save := func(action, provider, model string) string {
		w := adminPost(ui, action, s.token, `{"id":"demo","daily_limit":5,"root":{"kind":"chat","provider":"`+provider+`","model":"`+model+`"}}`)
		if w.Code != 200 {
			t.Fatalf("%s %s: %d %s", action, model, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if got := save("create", "openai", "gpt-reall"); !strings.Contains(got, `"unknown":"gpt-reall"`) || !strings.Contains(got, `"secret"`) {
		t.Errorf("typo not reported: %s", got)
	}
	for provider, model := range map[string]string{"openai": "gpt-real", "gemini": "gemini-real"} {
		if got := save("update", provider, model); strings.Contains(got, "unknown") {
			t.Errorf("listed %s model reported: %s", provider, got)
		}
	}
	list = `{}` // a list that cannot be read says nothing about the model
	if got := save("update", "openai", "anything"); strings.Contains(got, "unknown") {
		t.Errorf("unreadable list reported a model: %s", got)
	}
}
