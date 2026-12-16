package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testSecret = "shared-secret-abc" // the secret of the rig's one client, "saldo"

// rig is a handler on top of a counting fake provider and a captured log.
type rig struct {
	h       http.Handler
	clients []Client
	p       *Provider // nil: the add-on is off
	l       *Limiter
	logs    *Logs
	rl      *Log // the request log of the first client
	log     *bytes.Buffer
	calls   *atomic.Int32 // requests that reached the provider
}

// newRig builds a handler with one client "saldo" with the given daily cap; a
// nil prov means the add-on is off.
func newRig(t *testing.T, cap int, prov http.HandlerFunc) *rig {
	t.Helper()
	g := &rig{log: &bytes.Buffer{}, calls: &atomic.Int32{},
		clients: []Client{{Name: "saldo", Secret: testSecret, Profile: "saldo-categorise", DailyLimit: cap}}}
	g.setLogs(false)
	if prov != nil {
		pr := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			g.calls.Add(1)
			prov(w, r)
		})
		g.p = &pr
	}
	now := func() time.Time { return time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC) }
	g.withLimiter(NewLimiter(filepath.Join(t.TempDir(), "limit.json"), now))
	return g
}

// setLogs starts a fresh request log per client.
func (g *rig) setLogs(showText bool) {
	specs := make([]LogSpec, len(g.clients))
	for i, c := range g.clients {
		specs[i] = LogSpec{Name: c.Name, ShowText: showText}
	}
	g.logs = NewLogs(LogSize, specs)
	g.rl = nil
	if len(g.clients) > 0 {
		g.rl = g.logs.For(g.clients[0].Name)
	}
}

func (g *rig) withLimiter(l *Limiter) {
	g.l = l
	g.h = NewHandler(g.clients, g.p, l, slog.New(slog.NewTextHandler(g.log, nil)), g.logs)
}

// withText starts fresh request logs that keep the text of each call.
func (g *rig) withText() {
	g.setLogs(true)
	g.withLimiter(g.l)
}

// entries is the request log, newest first.
func (g *rig) entries() []Entry { return g.rl.Snapshot(0, 0).Entries }

// do sends one request; an empty token sends no Authorization header.
func (g *rig) do(method, path, token, body string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	g.h.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func (g *rig) classify(body string) (int, string) {
	return g.do(http.MethodPost, "/v1/classify", testSecret, body)
}

// classifyJSON marshals testRequest after mut has changed it.
func classifyJSON(t *testing.T, mut func(*Request)) string {
	t.Helper()
	r := testRequest()
	if mut != nil {
		mut(&r)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHandlerAuth(t *testing.T) {
	g := newRig(t, 10, reply(completion(`{"categoryId":"1"}`)))
	body := classifyJSON(t, nil)
	routes := []struct{ method, path string }{
		{http.MethodGet, "/v1/status"},
		{http.MethodPost, "/v1/classify"},
	}
	tokens := map[string]string{
		"no token":         "",
		"wrong token":      "not-the-secret",
		"same length":      strings.Repeat("x", len(testSecret)),
		"prefix of secret": testSecret[:len(testSecret)-1],
		"secret plus more": testSecret + "x",
	}
	for _, rt := range routes {
		for name, tok := range tokens {
			code, got := g.do(rt.method, rt.path, tok, body)
			if code != http.StatusUnauthorized || got != `{"error":"unauthorized"}` {
				t.Errorf("%s %s with %s: got %d %s", rt.method, rt.path, name, code, got)
			}
			req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(body))
			if tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
			rec := httptest.NewRecorder()
			g.h.ServeHTTP(rec, req)
			if rec.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("%s %s with %s: WWW-Authenticate %q", rt.method, rt.path, name, rec.Header().Get("WWW-Authenticate"))
			}
		}
		// Another scheme with the right secret in it is still no bearer token.
		req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(body))
		req.Header.Set("Authorization", "Basic "+testSecret)
		rec := httptest.NewRecorder()
		g.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s with Basic: got %d", rt.method, rt.path, rec.Code)
		}
		if code, _ := g.do(rt.method, rt.path, testSecret, body); code != http.StatusOK {
			t.Errorf("%s %s with the secret: got %d", rt.method, rt.path, code)
		}
	}
	if n := g.calls.Load(); n != 1 {
		t.Errorf("provider calls = %d, want 1 (only the one authorised classify)", n)
	}

	t.Run("healthz needs no token", func(t *testing.T) {
		code, got := g.do(http.MethodGet, "/healthz", "", "")
		if code != http.StatusOK {
			t.Fatalf("got %d %s", code, got)
		}
		if strings.Contains(got, "provider") || strings.Contains(got, "model") {
			t.Errorf("healthz shows data: %s", got)
		}
	})

	t.Run("no clients accepts nobody", func(t *testing.T) {
		h := NewHandler(nil, nil, NewLimiter(filepath.Join(t.TempDir(), "l.json"), time.Now), slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
		for _, auth := range []string{"Bearer ", "Bearer", "", "Bearer " + testSecret} {
			req := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("Authorization %q: got %d", auth, rec.Code)
			}
		}
	})
}

func TestClassifyValidation(t *testing.T) {
	g := newRig(t, 1, reply(completion(`{"categoryId":"1"}`)))

	many := func(n int) []Candidate {
		c := make([]Candidate, n)
		for i := range c {
			c[i] = Candidate{ID: int64(i + 1), Path: "Wonen > Energie"}
		}
		return c
	}
	cases := map[string]string{
		"direction uppercase":   classifyJSON(t, func(r *Request) { r.Direction = "IN" }),
		"direction empty":       classifyJSON(t, func(r *Request) { r.Direction = "" }),
		"direction other":       classifyJSON(t, func(r *Request) { r.Direction = "sideways" }),
		"501 candidates":        classifyJSON(t, func(r *Request) { r.Candidates = many(501) }),
		"empty candidate list":  classifyJSON(t, func(r *Request) { r.Candidates = []Candidate{} }),
		"null candidate list":   classifyJSON(t, func(r *Request) { r.Candidates = nil }),
		"duplicate id":          classifyJSON(t, func(r *Request) { r.Candidates = []Candidate{{1, "A"}, {2, "B"}, {1, "C"}} }),
		"id zero":               classifyJSON(t, func(r *Request) { r.Candidates = []Candidate{{0, "A"}} }),
		"id negative":           classifyJSON(t, func(r *Request) { r.Candidates = []Candidate{{-4, "A"}} }),
		"path over 200":         classifyJSON(t, func(r *Request) { r.Candidates = []Candidate{{1, strings.Repeat("a", 201)}} }),
		"path over 200 runes":   classifyJSON(t, func(r *Request) { r.Candidates = []Candidate{{1, strings.Repeat("é", 201)}} }),
		"body over 64 KiB":      classifyJSON(t, func(r *Request) { r.Communication = strings.Repeat("a", 70<<10) }),
		"padded over 64 KiB":    classifyJSON(t, nil) + strings.Repeat(" ", 65<<10),
		"unknown field":         `{"counterparty":"x","communication":"y","direction":"in","candidates":[{"id":1,"path":"A"}],"amount":12.5}`,
		"unknown candidate key": `{"counterparty":"x","communication":"y","direction":"in","candidates":[{"id":1,"path":"A","iban":"BE00"}]}`,
		"id not an integer":     `{"counterparty":"x","communication":"y","direction":"in","candidates":[{"id":1.5,"path":"A"}]}`,
		"not json":              `counterparty=x`,
		"empty body":            ``,
		"two objects":           classifyJSON(t, nil) + classifyJSON(t, nil),
	}
	for name, body := range cases {
		if code, got := g.classify(body); code != http.StatusBadRequest || got != `{"error":"bad_request"}` {
			t.Errorf("%s: got %d %s", name, code, got)
		}
	}
	if n := g.calls.Load(); n != 0 {
		t.Fatalf("provider calls = %d, want 0 for invalid requests", n)
	}
	// The cap is 1: if an invalid request had used a call, this one would be 429.
	if code, got := g.classify(classifyJSON(t, nil)); code != http.StatusOK {
		t.Fatalf("valid request after the invalid ones: got %d %s", code, got)
	}

	t.Run("the limits themselves are accepted", func(t *testing.T) {
		g := newRig(t, 10, reply(completion(`{"categoryId":"1"}`)))
		for name, mut := range map[string]func(*Request){
			"500 candidates": func(r *Request) { r.Candidates = many(500) },
			"path of 200":    func(r *Request) { r.Candidates = []Candidate{{1, strings.Repeat("é", 200)}} },
			"direction in":   func(r *Request) { r.Direction = "in" },
		} {
			if code, got := g.classify(classifyJSON(t, mut)); code != http.StatusOK {
				t.Errorf("%s: got %d %s", name, code, got)
			}
		}
	})
}

func TestClassifyHappyPath(t *testing.T) {
	answer := `{"categoryId":"2"}`
	g := newRig(t, 10, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, completion(answer)) })

	code, got := g.classify(classifyJSON(t, nil))
	if code != http.StatusOK || got != `{"categoryId":2}` {
		t.Fatalf("pick: got %d %s", code, got)
	}

	answer = `{"categoryId":"none"}`
	if code, got = g.classify(classifyJSON(t, nil)); code != http.StatusOK || got != `{"categoryId":null}` {
		t.Fatalf("none: got %d %s", code, got)
	}

	answer = `{"categoryId":"99"}` // not a candidate: dropped by the adapter
	if code, got = g.classify(classifyJSON(t, nil)); code != http.StatusOK || got != `{"categoryId":null}` {
		t.Fatalf("not a candidate: got %d %s", code, got)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/classify", strings.NewReader(classifyJSON(t, nil)))
	req.Header.Set("Authorization", "Bearer "+testSecret)
	rec := httptest.NewRecorder()
	g.h.ServeHTTP(rec, req)
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
}

func TestClassifyDailyLimit(t *testing.T) {
	g := newRig(t, 1, reply(completion(`{"categoryId":"1"}`)))
	if code, got := g.classify(classifyJSON(t, nil)); code != http.StatusOK || got != `{"categoryId":1}` {
		t.Fatalf("first: got %d %s", code, got)
	}
	code, got := g.classify(classifyJSON(t, nil))
	if code != http.StatusTooManyRequests || got != `{"error":"daily_limit"}` {
		t.Fatalf("second: got %d %s", code, got)
	}
	if n := g.calls.Load(); n != 1 {
		t.Errorf("provider calls = %d, want 1", n)
	}
}

func TestClassifyLimiterFails(t *testing.T) {
	g := newRig(t, 10, reply(completion(`{"categoryId":"1"}`)))
	// A counter file in a folder that does not exist cannot be saved.
	g.withLimiter(NewLimiter(filepath.Join(t.TempDir(), "missing", "limit.json"), time.Now))
	code, got := g.classify(classifyJSON(t, nil))
	if code != http.StatusInternalServerError || got != `{"error":"internal"}` {
		t.Fatalf("got %d %s", code, got)
	}
	if n := g.calls.Load(); n != 0 {
		t.Errorf("provider calls = %d, want 0 when the cap cannot be counted", n)
	}
}

func TestClassifyProviderDown(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"status 500": func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", http.StatusInternalServerError) },
		"status 401": func(w http.ResponseWriter, r *http.Request) { http.Error(w, "bad key", http.StatusUnauthorized) },
		"not a chat": reply("<html>login</html>"),
		"cut off body": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "{")
		},
	}
	for name, prov := range cases {
		g := newRig(t, 10, prov)
		code, got := g.classify(classifyJSON(t, nil))
		if code != http.StatusBadGateway || got != `{"error":"provider"}` {
			t.Errorf("%s: got %d %s", name, code, got)
		}
	}

	t.Run("unreachable", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		p, err := Preset("custom", testKey, "m", srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		srv.Close()
		logs := NewLogs(LogSize, []LogSpec{{Name: "saldo"}})
		clients := []Client{{Name: "saldo", Secret: testSecret, Profile: "saldo-categorise", DailyLimit: 5}}
		h := NewHandler(clients, &p, NewLimiter(filepath.Join(t.TempDir(), "l.json"), time.Now), slog.New(slog.NewTextHandler(io.Discard, nil)), logs)
		req := httptest.NewRequest(http.MethodPost, "/v1/classify", strings.NewReader(classifyJSON(t, nil)))
		req.Header.Set("Authorization", "Bearer "+testSecret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadGateway || strings.TrimSpace(rec.Body.String()) != `{"error":"provider"}` {
			t.Fatalf("got %d %s", rec.Code, rec.Body)
		}
		if e := logs.For("saldo").Snapshot(0, 0).Entries; len(e) != 1 || e[0].Outcome != "provider_error" {
			t.Errorf("unreachable provider: log = %+v, want one provider_error", e)
		}
	})
}

func TestClassifyClientGone(t *testing.T) {
	g := newRig(t, 10, reply(completion(`{"categoryId":"1"}`)))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/v1/classify", strings.NewReader(classifyJSON(t, nil))).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+testSecret)
	rec := httptest.NewRecorder()
	g.h.ServeHTTP(rec, req)

	// Nobody is listening: no outage answer, no outage in the log.
	if rec.Code == http.StatusBadGateway || strings.Contains(rec.Body.String(), "provider") {
		t.Errorf("answered a gone client with %d %s", rec.Code, rec.Body)
	}
	if out := g.log.String(); strings.Contains(out, "provider") || strings.Contains(out, "502") {
		t.Errorf("a client that went away was logged as an outage: %s", out)
	}
	// ... and it is no entry of the request log either: it says nothing about the provider.
	if e := g.entries(); len(e) != 0 {
		t.Errorf("a client that went away was recorded: %+v", e)
	}
}

func TestOff(t *testing.T) {
	g := newRig(t, 10, nil)
	code, got := g.classify(classifyJSON(t, nil))
	if code != http.StatusServiceUnavailable || got != `{"error":"off"}` {
		t.Fatalf("classify: got %d %s", code, got)
	}
	code, got = g.do(http.MethodGet, "/v1/status", testSecret, "")
	var st struct {
		Enabled, Ready bool
	}
	if code != http.StatusOK || json.Unmarshal([]byte(got), &st) != nil || st.Enabled || st.Ready {
		t.Fatalf("status: got %d %s", code, got)
	}
	if code, _ = g.do(http.MethodGet, "/v1/status", "", ""); code != http.StatusUnauthorized {
		t.Errorf("status without a token: got %d", code)
	}
	if code, _ = g.do(http.MethodGet, "/healthz", "", ""); code != http.StatusOK {
		t.Errorf("healthz while off: got %d", code)
	}
}

func TestStatus(t *testing.T) {
	g := newRig(t, 10, reply(completion(`{"categoryId":"1"}`)))
	code, got := g.do(http.MethodGet, "/v1/status", testSecret, "")
	if code != http.StatusOK {
		t.Fatalf("got %d %s", code, got)
	}
	want := `{"contract":1,"enabled":true,"ready":true,"provider":"custom","model":"test-model","leavesNetwork":false,` +
		`"client":"saldo","profile":"saldo-categorise","kind":"choose","limit":{"perDay":10,"usedToday":0}}`
	if got != want {
		t.Errorf("status = %s\nwant %s", got, want)
	}
	// usedToday follows the limiter.
	g.classify(classifyJSON(t, nil))
	g.classify(classifyJSON(t, nil))
	if _, got = g.do(http.MethodGet, "/v1/status", testSecret, ""); !strings.Contains(got, `"limit":{"perDay":10,"usedToday":2}`) {
		t.Errorf("status after two calls = %s", got)
	}

	t.Run("off: provider and model empty, the client part unchanged", func(t *testing.T) {
		g := newRig(t, 300, nil)
		want := `{"contract":1,"enabled":false,"ready":false,"provider":"","model":"","leavesNetwork":false,` +
			`"client":"saldo","profile":"saldo-categorise","kind":"choose","limit":{"perDay":300,"usedToday":0}}`
		if _, got := g.do(http.MethodGet, "/v1/status", testSecret, ""); got != want {
			t.Errorf("status = %s\nwant %s", got, want)
		}
	})
}

func TestNothingLeaks(t *testing.T) {
	const (
		comm  = "Leaktest-mededeling-9917"
		cpty  = "Leaktest Tegenpartij BV"
		wrong = "wrong-token-4471"
	)
	// The fake provider echoes everything it knows into its error pages.
	echo := func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		http.Error(w, "denied for "+r.Header.Get("Authorization")+" "+string(b), http.StatusUnauthorized)
	}
	secrets := []string{testKey, testSecret, comm, cpty, wrong}

	var seen []string
	run := func(g *rig, steps func()) {
		steps()
		seen = append(seen, g.log.String())
	}
	body := classifyJSON(t, func(r *Request) { r.Communication, r.Counterparty = comm, cpty })
	record := func(code int, got string) { seen = append(seen, got) }

	down := newRig(t, 2, echo)
	run(down, func() {
		record(down.classify(body))
		record(down.classify(body))
		record(down.classify(body)) // third call is over the cap
		record(down.do(http.MethodPost, "/v1/classify", wrong, body))
		record(down.do(http.MethodGet, "/v1/status", wrong, ""))
		record(down.classify(strings.Repeat("{", 100)))
	})
	up := newRig(t, 2, reply(completion(`{"categoryId":"none"}`)))
	run(up, func() {
		record(up.classify(body))
		record(up.do(http.MethodGet, "/v1/status", testSecret, ""))
	})
	off := newRig(t, 2, nil)
	run(off, func() { record(off.classify(body)) })

	for i, s := range seen {
		for _, secret := range secrets {
			if strings.Contains(s, secret) {
				t.Errorf("output %d contains %q: %s", i, secret, s)
			}
		}
	}
	if !strings.Contains(down.log.String(), "502") {
		t.Errorf("expected the status code in the log, got: %s", down.log)
	}
}

func TestClassifyRecordsEachOutcome(t *testing.T) {
	usage := `{"prompt_tokens":70,"completion_tokens":6}`
	slow := func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}
	cases := []struct {
		name        string
		prov        http.HandlerFunc
		timeout     time.Duration // provider client timeout, 0 keeps the default
		wantStatus  int
		outcome     string
		answerID    string
		answerLabel string
		tokens      bool
	}{
		{"answered", reply(withUsage(`{"categoryId":"2"}`, usage)), 0, 200, "answered", "2", "Eten > Supermarkt", true},
		{"none", reply(withUsage(`{"categoryId":"none"}`, usage)), 0, 200, "none", "", "", true},
		{"rejected foreign id", reply(withUsage(`{"categoryId":"99"}`, usage)), 0, 200, "rejected", "", "", true},
		{"rejected prose", reply(completion(`I think this is groceries.`)), 0, 200, "rejected", "", "", false},
		{"provider status 500", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", 500) }, 0, 502, "provider_error", "", "", false},
		{"provider status 401", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "bad key", 401) }, 0, 502, "provider_error", "", "", false},
		{"provider sends no chat", reply("<html>login</html>"), 0, 502, "provider_error", "", "", false},
		{"provider too slow", slow, 50 * time.Millisecond, 502, "timeout", "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := newRig(t, 10, c.prov)
			g.withText()
			if c.timeout > 0 {
				g.p.Client.Timeout = c.timeout
			}
			if code, got := g.classify(classifyJSON(t, nil)); code != c.wantStatus {
				t.Fatalf("status = %d %s, want %d", code, got, c.wantStatus)
			}
			e := g.entries()
			if len(e) != 1 {
				t.Fatalf("entries = %+v, want one", e)
			}
			got := e[0]
			if got.Outcome != c.outcome || got.AnswerID != c.answerID || got.AnswerLabel != c.answerLabel {
				t.Errorf("entry = %+v, want outcome %s, answer %q %q", got, c.outcome, c.answerID, c.answerLabel)
			}
			// The model is what the add-on is configured with, the same text Saldo stores.
			if got.Model != "custom/test-model" || got.Fields["direction"] != "out" || got.Options != 3 {
				t.Errorf("model %q, fields %v, options %d", got.Model, got.Fields, got.Options)
			}
			if got.At.IsZero() || time.Since(got.At) > time.Minute {
				t.Errorf("At = %v", got.At)
			}
			if c.tokens != (got.TokensIn != nil && got.TokensOut != nil) || (c.tokens && (*got.TokensIn != 70 || *got.TokensOut != 6)) {
				t.Errorf("tokens = %v / %v, want present=%v (70 / 6)", got.TokensIn, got.TokensOut, c.tokens)
			}
			if got.Millis < 0 || (c.outcome == "timeout" && got.Millis < 40) {
				t.Errorf("Millis = %d", got.Millis)
			}
		})
	}

	t.Run("daily limit: recorded, no provider call, no duration", func(t *testing.T) {
		g := newRig(t, 1, reply(withUsage(`{"categoryId":"1"}`, usage)))
		g.withText()
		g.classify(classifyJSON(t, nil))
		code, _ := g.classify(classifyJSON(t, func(r *Request) { r.Direction = "in" }))
		if code != http.StatusTooManyRequests {
			t.Fatalf("second call: %d", code)
		}
		e := g.entries()
		if len(e) != 2 || e[0].Outcome != "daily_limit" || e[1].Outcome != "answered" {
			t.Fatalf("entries = %+v, want daily_limit over answered", e)
		}
		if e[0].Millis != 0 || e[0].TokensIn != nil || e[0].TokensOut != nil || e[0].Model != "custom/test-model" || e[0].Fields["direction"] != "in" {
			t.Errorf("daily_limit entry = %+v", e[0])
		}
		if n := g.calls.Load(); n != 1 {
			t.Errorf("provider calls = %d, want 1", n)
		}
		if st := g.rl.Snapshot(0, 0).Stats; st.Calls != 1 || st.Counts["daily_limit"] != 1 {
			t.Errorf("stats = %+v: the refused call is counted by outcome, it is no provider call", st)
		}
	})

	t.Run("the duration is the provider call", func(t *testing.T) {
		g := newRig(t, 10, func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(40 * time.Millisecond)
			io.WriteString(w, completion(`{"categoryId":"1"}`))
		})
		g.classify(classifyJSON(t, nil))
		if e := g.entries(); len(e) != 1 || e[0].Millis < 35 {
			t.Errorf("entries = %+v, want Millis of at least 35", e)
		}
	})

	t.Run("a call the limiter could not count is no entry", func(t *testing.T) {
		g := newRig(t, 10, reply(completion(`{"categoryId":"1"}`)))
		g.withLimiter(NewLimiter(filepath.Join(t.TempDir(), "missing", "limit.json"), time.Now))
		if code, _ := g.classify(classifyJSON(t, nil)); code != http.StatusInternalServerError {
			t.Fatalf("status = %d", code)
		}
		if e := g.entries(); len(e) != 0 {
			t.Errorf("entries = %+v", e)
		}
	})

	t.Run("newest first, one entry per call", func(t *testing.T) {
		g := newRig(t, 10, reply(completion(`{"categoryId":"1"}`)))
		g.withText()
		for _, dir := range []string{"in", "out", "in"} {
			g.classify(classifyJSON(t, func(r *Request) { r.Direction = dir }))
		}
		e := g.entries()
		if len(e) != 3 || e[0].Fields["direction"] != "in" || e[1].Fields["direction"] != "out" || e[2].Fields["direction"] != "in" || e[0].At.Before(e[2].At) {
			t.Errorf("entries = %+v", e)
		}
	})
}

func TestClassifyLogText(t *testing.T) {
	const (
		cpty = "Bakkerij \"Jan\" <b>Lekker</b>"
		comm = "Brood en koeken\nvoor de feestdag"
	)
	body := classifyJSON(t, func(r *Request) { r.Counterparty, r.Communication = cpty, comm })

	t.Run("off (the default): no text anywhere in what the page can read", func(t *testing.T) {
		g := newRig(t, 10, reply(completion(`{"categoryId":"2"}`)))
		g.classify(body)
		s := g.rl.Snapshot(0, 0)
		raw, _ := json.Marshal(s)
		for _, text := range []string{"Bakkerij", "Brood", "Eten", "Supermarkt"} {
			if strings.Contains(string(raw), text) {
				t.Errorf("the log holds %q with the option off: %s", text, raw)
			}
		}
		e := s.Entries[0]
		if s.ShowText || e.Outcome != "answered" || e.Options != 0 || e.AnswerID != "" || e.Fields != nil {
			t.Errorf("snapshot = %+v", s)
		}
	})

	t.Run("on: the text as received, the number of candidates and the answer", func(t *testing.T) {
		g := newRig(t, 10, reply(completion(`{"categoryId":"3"}`)))
		g.withText()
		g.classify(body)
		e := g.entries()[0]
		if e.Fields["counterparty"] != cpty || e.Fields["communication"] != comm || e.Fields["direction"] != "out" || len(e.Fields) != 3 ||
			e.Options != 3 || e.AnswerID != "3" || e.AnswerLabel != "Vervoer > Brandstof" {
			t.Errorf("entry = %+v", e)
		}
	})

	t.Run("on: a long text is cut at 200 characters, the call itself is not", func(t *testing.T) {
		g := newRig(t, 10, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, completion(`{"categoryId":"1"}`)) })
		g.withText()
		long := classifyJSON(t, func(r *Request) {
			r.Counterparty, r.Communication = strings.Repeat("é", 5000), strings.Repeat("x", 9000)
		})
		if code, got := g.classify(long); code != http.StatusOK {
			t.Fatalf("got %d %s", code, got)
		}
		e := g.entries()[0]
		if n := len([]rune(e.Fields["counterparty"])); n != 200 {
			t.Errorf("counterparty has %d characters", n)
		}
		if n := len([]rune(e.Fields["communication"])); n != 200 {
			t.Errorf("communication has %d characters", n)
		}
	})

	t.Run("on: a refused daily-limit call keeps its text too", func(t *testing.T) {
		g := newRig(t, 1, reply(completion(`{"categoryId":"1"}`)))
		g.withText()
		g.classify(body)
		g.classify(body)
		if e := g.entries()[0]; e.Outcome != "daily_limit" || e.Fields["counterparty"] != cpty || e.AnswerLabel != "" {
			t.Errorf("entry = %+v", e)
		}
	})
}

func TestRefusedRequestsAreOnlyCounted(t *testing.T) {
	const secretText = "Verboden-tekst-5521"
	g := newRig(t, 10, reply(completion(`{"categoryId":"1"}`)))
	g.withText() // even with text on, a request that was refused leaves no text behind
	valid := classifyJSON(t, func(r *Request) { r.Counterparty, r.Communication = secretText, secretText })
	invalid := classifyJSON(t, func(r *Request) { r.Counterparty, r.Direction = secretText, "sideways" })

	for _, tok := range []string{"", "wrong-token-1", strings.Repeat("x", len(testSecret))} {
		if code, _ := g.do(http.MethodPost, "/v1/classify", tok, valid); code != http.StatusUnauthorized {
			t.Fatalf("token %q: %d", tok, code)
		}
	}
	if code, _ := g.do(http.MethodGet, "/v1/status", "wrong-token-2", ""); code != http.StatusUnauthorized {
		t.Fatalf("status with a wrong token: %d", code)
	}
	for i := 0; i < 2; i++ {
		if code, _ := g.classify(invalid); code != http.StatusBadRequest {
			t.Fatalf("invalid request: %d", code)
		}
	}
	if code, _ := g.do(http.MethodGet, "/v1/status", testSecret, ""); code != http.StatusOK {
		t.Fatalf("status with the secret: %d", code)
	}

	s := g.rl.Snapshot(0, 0)
	if len(s.Entries) != 0 {
		t.Errorf("refused requests were listed: %+v", s.Entries)
	}
	if s.Stats.Counts["auth_failed"] != 4 || s.Stats.Counts["bad_request"] != 2 || len(s.Stats.Counts) != 2 {
		t.Errorf("counts = %v, want auth_failed 4 and bad_request 2", s.Stats.Counts)
	}
	if n := g.calls.Load(); n != 0 {
		t.Errorf("provider calls = %d", n)
	}
	if raw, _ := json.Marshal(s); strings.Contains(string(raw), secretText) {
		t.Errorf("the text of a refused request reached the log: %s", raw)
	}
}

func TestHandlerWithoutRequestLog(t *testing.T) {
	g := newRig(t, 1, reply(completion(`{"categoryId":"1"}`)))
	g.logs = nil // no log at all: NewHandler(..., nil)
	g.withLimiter(g.l)
	if code, got := g.classify(classifyJSON(t, nil)); code != http.StatusOK || got != `{"categoryId":1}` {
		t.Fatalf("classify: %d %s", code, got)
	}
	if code, _ := g.classify(classifyJSON(t, nil)); code != http.StatusTooManyRequests {
		t.Fatalf("second classify: %d", code)
	}
	if code, _ := g.classify("{"); code != http.StatusBadRequest {
		t.Fatalf("bad request: %d", code)
	}
	if code, _ := g.do(http.MethodPost, "/v1/classify", "nope", ""); code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", code)
	}
}
