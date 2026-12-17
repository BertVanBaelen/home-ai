package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Invented secrets of two clients; bravo's starts with alpha's.
const (
	alphaSecret = "alpha-secret-0001"
	bravoSecret = alphaSecret + "-bravo"
)

func twoClients(capA, capB int) []Client {
	return []Client{
		{Name: "alpha", Secret: alphaSecret, Profile: "saldo-categorise", DailyLimit: capA},
		{Name: "bravo", Secret: bravoSecret, Profile: "saldo-categorise", DailyLimit: capB, Context: "Bravo-context-text"},
	}
}

func TestValidateClients(t *testing.T) {
	base := func() []Client { return twoClients(300, 300) }
	if err := validateClients(base()); err != nil {
		t.Fatalf("two valid clients: %v", err)
	}
	if err := validateClients(nil); err != nil {
		t.Fatalf("no clients: %v", err)
	}

	refused := []struct {
		name  string
		mut   func(c *Client)
		field string // the option path the error must name
		value string // what the error must not hold ("" when nothing to look for)
	}{
		{"empty name", func(c *Client) { c.Name = "" }, "clients[1].name", ""},
		{"41-character name", func(c *Client) { c.Name = strings.Repeat("n", 41) }, "clients[1].name", strings.Repeat("n", 41)},
		{"name with a space", func(c *Client) { c.Name = "my app" }, "clients[1].name", "my app"},
		{"name with a slash", func(c *Client) { c.Name = "../x" }, "clients[1].name", "../x"},
		{"duplicate name in another case", func(c *Client) { c.Name = "ALPHA" }, "clients[1].name", "ALPHA"},
		{"secret of 15 runes", func(c *Client) { c.Secret = "ééééééééééééééé" }, "clients[1].secret", "ééééééééééééééé"},
		{"duplicate secret", func(c *Client) { c.Secret = alphaSecret }, "clients[1].secret", alphaSecret},
		{"unknown profile", func(c *Client) { c.Profile = "nope-profile" }, "clients[1].profile", "nope-profile"},
		{"empty profile", func(c *Client) { c.Profile = "" }, "clients[1].profile", ""},
		{"context of 501 runes", func(c *Client) { c.Context = strings.Repeat("é", 501) }, "clients[1].context", strings.Repeat("é", 501)},
		{"daily_limit 5001", func(c *Client) { c.DailyLimit = 5001 }, "clients[1].daily_limit", "5001"},
		{"daily_limit negative", func(c *Client) { c.DailyLimit = -7 }, "clients[1].daily_limit", "-7"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			cs := base()
			tc.mut(&cs[1])
			err := validateClients(cs)
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("err = %v, want one naming %s", err, tc.field)
			}
			for _, v := range []string{tc.value, alphaSecret, bravoSecret, "Bravo-context-text"} {
				if v != "" && strings.Contains(err.Error(), v) {
					t.Errorf("error %q holds the value %q", err, v)
				}
			}
		})
	}

	accepted := map[string]func(c *Client){
		"secret of 16 runes":  func(c *Client) { c.Secret = "éééééééééééééééé" },
		"context of 500":      func(c *Client) { c.Context = strings.Repeat("é", 500) },
		"40-character name":   func(c *Client) { c.Name = strings.Repeat("n", 40) },
		"name of every class": func(c *Client) { c.Name = "Az09_.-" },
		"daily_limit 5000":    func(c *Client) { c.DailyLimit = 5000 },
		"daily_limit 1":       func(c *Client) { c.DailyLimit = 1 },
	}
	for name, mut := range accepted {
		cs := base()
		mut(&cs[1])
		if err := validateClients(cs); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestClientStringHidesSecretAndContext(t *testing.T) {
	c := twoClients(300, 300)[1]
	want := "name=bravo profile=saldo-categorise daily_limit=300 show_requests=false context=set"
	if c.String() != want {
		t.Errorf("String() = %q, want %q", c.String(), want)
	}
	cs := []Client{c}
	for _, got := range []string{fmt.Sprint(c), fmt.Sprintf("%v %+v %s %#v", c, c, c, c), fmt.Sprint(&c), fmt.Sprintf("%v %+v %#v", cs, cs, cs)} {
		if strings.Contains(got, bravoSecret) || strings.Contains(got, "Bravo-context-text") {
			t.Errorf("%q leaks the secret or the context", got)
		}
	}
	if s := (Client{Name: "x"}).String(); !strings.Contains(s, "context=unset") {
		t.Errorf("String() = %q, want context=unset", s)
	}
}

// clientsRig is a handler with the given clients on a counting fake provider,
// with text kept in every client's log.
func clientsRig(t *testing.T, clients []Client, prov http.HandlerFunc) *rig {
	t.Helper()
	g := newRig(t, 0, prov)
	g.clients = clients
	g.withText()
	return g
}

func (g *rig) status(token string) (int, map[string]any) {
	code, body := g.do(http.MethodGet, "/v1/status", token, "")
	var st map[string]any
	json.Unmarshal([]byte(body), &st)
	return code, st
}

func TestTokenResolvesToItsClient(t *testing.T) {
	g := clientsRig(t, twoClients(300, 300), reply(completion(`{"choice":"1"}`)))
	// bravo's secret starts with alpha's: each still resolves to its own client.
	for tok, want := range map[string]string{alphaSecret: "alpha", bravoSecret: "bravo"} {
		if code, st := g.status(tok); code != http.StatusOK || st["client"] != want {
			t.Errorf("token of %s: %d %v", want, code, st)
		}
	}
	for name, tok := range map[string]string{
		"alpha minus one":   alphaSecret[:len(alphaSecret)-1],
		"bravo minus one":   bravoSecret[:len(bravoSecret)-1],
		"bravo plus more":   bravoSecret + "x",
		"between the two":   alphaSecret + "-",
		"both run together": alphaSecret + bravoSecret,
		"no token":          "",
	} {
		for _, rt := range []struct{ method, path string }{{http.MethodGet, "/v1/status"}, {http.MethodPost, "/v1/choose"}} {
			req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(chooseJSON(t, nil)))
			if tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
			rec := httptest.NewRecorder()
			g.h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized || strings.TrimSpace(rec.Body.String()) != `{"error":"unauthorized"}` || rec.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("%s %s with %s: %d %s %v", rt.method, rt.path, name, rec.Code, rec.Body, rec.Header())
			}
		}
	}
	if n := g.calls.Load(); n != 0 {
		t.Errorf("provider calls = %d", n)
	}
}

func TestNewHandlerCopiesTheClients(t *testing.T) {
	g := clientsRig(t, twoClients(300, 300), reply(pick("1")))
	// The caller changes its slice after NewHandler: the live handler must not notice.
	g.clients[0].Name, g.clients[0].Secret = "changed", "changed-secret-0001"
	g.clients[1].Secret = "changed-secret-0002"
	for tok, want := range map[string]string{alphaSecret: "alpha", bravoSecret: "bravo"} {
		if code, st := g.status(tok); code != http.StatusOK || st["client"] != want {
			t.Errorf("token of %s after the caller changed its slice: %d %v", want, code, st)
		}
	}
	if code, _ := g.status("changed-secret-0001"); code != http.StatusUnauthorized {
		t.Errorf("a secret that only the caller's slice holds got %d, want 401", code)
	}
}

func TestNoClientsLetsNobodyIn(t *testing.T) {
	g := clientsRig(t, nil, reply(completion(`{"choice":"1"}`)))
	for _, auth := range []string{"", "Bearer", "Bearer ", "Bearer " + testSecret, "Bearer " + alphaSecret} {
		for _, rt := range []struct{ method, path string }{{http.MethodGet, "/v1/status"}, {http.MethodPost, "/v1/choose"}} {
			req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(chooseJSON(t, nil)))
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			rec := httptest.NewRecorder()
			g.h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s with %q: %d", rt.method, rt.path, auth, rec.Code)
			}
		}
	}
}

func TestStatusShowsTheCallerOnly(t *testing.T) {
	g := clientsRig(t, twoClients(7, 40), reply(completion(`{"choice":"1"}`)))
	g.do(http.MethodPost, "/v1/choose", bravoSecret, chooseJSON(t, nil))
	g.do(http.MethodPost, "/v1/choose", bravoSecret, chooseJSON(t, nil))
	g.do(http.MethodPost, "/v1/choose", alphaSecret, chooseJSON(t, nil))

	code, body := g.do(http.MethodGet, "/v1/status", alphaSecret, "")
	if code != http.StatusOK {
		t.Fatalf("status: %d %s", code, body)
	}
	want := `{"contract":1,"enabled":true,"ready":true,"provider":"custom","model":"test-model","leavesNetwork":false,` +
		`"client":"alpha","profile":"saldo-categorise","kind":"choose","limit":{"perDay":7,"usedToday":1}}`
	if body != want {
		t.Errorf("alpha's status = %s\nwant %s", body, want)
	}
	for _, other := range []string{"bravo", bravoSecret, "40", "Bravo-context"} {
		if strings.Contains(body, other) {
			t.Errorf("alpha's status holds %q of bravo: %s", other, body)
		}
	}
	if _, st := g.status(bravoSecret); st["client"] != "bravo" || fmt.Sprint(st["limit"]) != "map[perDay:40 usedToday:2]" {
		t.Errorf("bravo's status = %v", st)
	}
}

func TestClientsHaveTheirOwnLogAndCap(t *testing.T) {
	g := clientsRig(t, twoClients(1, 5), reply(completion(`{"choice":"2"}`)))
	alpha := chooseJSON(t, func(r *ChooseRequest) { r.Fields["counterparty"] = "Alpha-tegenpartij" })
	bravo := chooseJSON(t, func(r *ChooseRequest) { r.Fields["counterparty"] = "Bravo-tegenpartij" })

	if code, got := g.do(http.MethodPost, "/v1/choose", alphaSecret, alpha); code != http.StatusOK {
		t.Fatalf("alpha first: %d %s", code, got)
	}
	// alpha is at its cap of 1; bravo is untouched by that.
	if code, got := g.do(http.MethodPost, "/v1/choose", alphaSecret, alpha); code != http.StatusTooManyRequests || got != `{"error":"daily_limit"}` {
		t.Fatalf("alpha over its cap: %d %s", code, got)
	}
	for i := 0; i < 2; i++ {
		if code, got := g.do(http.MethodPost, "/v1/choose", bravoSecret, bravo); code != http.StatusOK || got != `{"choice":"2"}` {
			t.Fatalf("bravo call %d: %d %s", i+1, code, got)
		}
	}
	if n := g.calls.Load(); n != 3 {
		t.Errorf("provider calls = %d, want 3", n)
	}
	if used, _ := g.l.Today("alpha", 1); used != 1 {
		t.Errorf("alpha used %d, want 1", used)
	}
	if used, _ := g.l.Today("bravo", 5); used != 2 {
		t.Errorf("bravo used %d, want 2", used)
	}

	a, b := g.logs.For("alpha").Snapshot(0, 0), g.logs.For("bravo").Snapshot(0, 0)
	if len(a.Entries) != 2 || a.Entries[0].Outcome != "daily_limit" || a.Entries[1].Outcome != "answered" {
		t.Errorf("alpha's log = %+v", a.Entries)
	}
	if len(b.Entries) != 2 || b.Entries[0].Outcome != "answered" || b.Entries[0].Fields["counterparty"] != "Bravo-tegenpartij" {
		t.Errorf("bravo's log = %+v", b.Entries)
	}
	rawA, _ := json.Marshal(a)
	rawB, _ := json.Marshal(b)
	if strings.Contains(string(rawB), "Alpha") || strings.Contains(string(rawA), "Bravo") {
		t.Errorf("one client's text is in the other's log:\nalpha %s\nbravo %s", rawA, rawB)
	}

	// A bad request is counted in the caller's log only.
	g.do(http.MethodPost, "/v1/choose", bravoSecret, "{")
	if a, b := g.logs.For("alpha").Snapshot(0, 0), g.logs.For("bravo").Snapshot(0, 0); a.Stats.Counts["bad_request"] != 0 || b.Stats.Counts["bad_request"] != 1 {
		t.Errorf("bad_request counts: alpha %v, bravo %v", a.Stats.Counts, b.Stats.Counts)
	}
}

// A 401 belongs to no client: it is counted once for the whole gateway, and no
// client's log (entries, figures, counts) changes by it, so a stranger without a
// secret cannot change what any client's page shows.
func TestAuthFailureBelongsToNoClient(t *testing.T) {
	g := clientsRig(t, twoClients(5, 5), reply(completion(`{"choice":"2"}`)))
	g.do(http.MethodPost, "/v1/choose", alphaSecret, chooseJSON(t, nil))
	g.do(http.MethodPost, "/v1/choose", bravoSecret, chooseJSON(t, nil))
	g.do(http.MethodPost, "/v1/choose", bravoSecret, "{") // a count of bravo's own
	snaps := func() map[string]string {
		m := map[string]string{}
		for _, c := range g.clients {
			raw, _ := json.Marshal(g.logs.For(c.Name).Snapshot(1, 5))
			m[c.Name] = string(raw)
		}
		return m
	}
	before := snaps()
	if n := g.logs.AuthFailures(); n != 0 {
		t.Fatalf("AuthFailures = %d before any 401", n)
	}

	attempts := []struct{ method, path, token string }{
		{http.MethodPost, "/v1/choose", ""},
		{http.MethodPost, "/v1/choose", "wrong-token-0001"},
		{http.MethodGet, "/v1/status", ""},
		{http.MethodGet, "/v1/status", alphaSecret[:len(alphaSecret)-1]},
		{http.MethodPost, "/v1/choose", bravoSecret + "x"},
		{http.MethodPost, "/v1/choose", testSecret}, // the secret of a client that is not in this rig
	}
	for _, a := range attempts {
		if code, _ := g.do(a.method, a.path, a.token, chooseJSON(t, nil)); code != http.StatusUnauthorized {
			t.Fatalf("%s %s with %q: %d, want 401", a.method, a.path, a.token, code)
		}
	}
	if n := g.logs.AuthFailures(); n != int64(len(attempts)) {
		t.Errorf("AuthFailures = %d, want %d", n, len(attempts))
	}
	for name, raw := range snaps() {
		if raw != before[name] {
			t.Errorf("a 401 changed %s's log:\nbefore %s\nafter  %s", name, before[name], raw)
		}
	}
	// A call that does get in is counted by its client and adds nothing to the gateway-wide number.
	g.do(http.MethodPost, "/v1/choose", alphaSecret, chooseJSON(t, nil))
	if n := g.logs.AuthFailures(); n != int64(len(attempts)) {
		t.Errorf("AuthFailures = %d after an authorised call", n)
	}
}

// A 401 takes no lock of any client's log: with every client's log locked, a
// failed sign-in still gets its answer.
func TestAuthFailureTakesNoClientLogLock(t *testing.T) {
	g := clientsRig(t, twoClients(5, 5), reply(completion(`{"choice":"2"}`)))
	for _, c := range g.clients {
		l := g.logs.For(c.Name)
		l.mu.Lock()
		defer l.mu.Unlock()
	}
	done := make(chan int, 1)
	go func() {
		code, _ := g.do(http.MethodPost, "/v1/choose", "wrong-token-0001", chooseJSON(t, nil))
		done <- code
	}()
	select {
	case code := <-done:
		if code != http.StatusUnauthorized {
			t.Errorf("got %d, want 401", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a failed sign-in waits for a client's log lock")
	}
}

func TestCountsSurviveARestartPerClient(t *testing.T) {
	path := filepath.Join(t.TempDir(), "limit.json")
	now := func() time.Time { return time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC) }
	g := clientsRig(t, twoClients(1, 5), reply(completion(`{"choice":"1"}`)))
	g.withLimiter(NewLimiter(path, now))
	g.do(http.MethodPost, "/v1/choose", alphaSecret, chooseJSON(t, nil))

	g.withLimiter(NewLimiter(path, now)) // a restart
	if code, _ := g.do(http.MethodPost, "/v1/choose", alphaSecret, chooseJSON(t, nil)); code != http.StatusTooManyRequests {
		t.Errorf("alpha after a restart: %d, want 429", code)
	}
	if code, _ := g.do(http.MethodPost, "/v1/choose", bravoSecret, chooseJSON(t, nil)); code != http.StatusOK {
		t.Errorf("bravo after a restart: %d", code)
	}
	// Renaming alpha starts a fresh count.
	g.clients[0].Name = "alpha2"
	g.withText()
	if code, _ := g.do(http.MethodPost, "/v1/choose", alphaSecret, chooseJSON(t, nil)); code != http.StatusOK {
		t.Errorf("renamed alpha: %d, want a fresh count", code)
	}
}

func TestNoClientTextOrSecretInTheLog(t *testing.T) {
	const (
		cptyA, commA = "Leak-alpha-tegenpartij", "Leak-alpha-mededeling"
		cptyB, commB = "Leak-bravo-tegenpartij", "Leak-bravo-mededeling"
	)
	g := clientsRig(t, twoClients(1, 5), reply(completion(`{"choice":"2"}`))) // g.log is a slog text handler

	steps := []struct{ tok, body string }{
		{alphaSecret, chooseJSON(t, func(r *ChooseRequest) { r.Fields["counterparty"], r.Fields["communication"] = cptyA, commA })},
		{alphaSecret, chooseJSON(t, func(r *ChooseRequest) { r.Fields["counterparty"], r.Fields["communication"] = cptyA, commA })}, // over the cap
		{bravoSecret, chooseJSON(t, func(r *ChooseRequest) { r.Fields["counterparty"], r.Fields["communication"] = cptyB, commB })},
		{bravoSecret, `{"counterparty":"` + cptyB + `"}`}, // bad request
		{"wrong-" + alphaSecret, chooseJSON(t, nil)},
	}
	for _, s := range steps {
		g.do(http.MethodPost, "/v1/choose", s.tok, s.body)
	}
	g.status(alphaSecret)
	g.status(bravoSecret)

	out := g.log.String()
	for _, secret := range []string{alphaSecret, bravoSecret, testKey, cptyA, commA, cptyB, commB, "Bravo-context-text", "Supermarkt"} {
		if strings.Contains(out, secret) {
			t.Errorf("the log holds %q:\n%s", secret, out)
		}
	}
	if !strings.Contains(out, "client=alpha") || !strings.Contains(out, "client=bravo") || !strings.Contains(out, "status=429") {
		t.Errorf("the log should name the caller and the status:\n%s", out)
	}
}
