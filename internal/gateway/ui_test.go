package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	supervisor  = "172.30.32.2:48123" // a request as the Supervisor's Ingress proxy makes it
	wantCSP     = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'"
	testAddress = "ha-box" // the gateway's own hostname as the page is given it (the port is fixed at 8099)
)

// uiRig is the page handler for one client "saldo" whose log holds one call with
// a hostile counterparty.
func uiRig(t *testing.T, showText bool) (h http.Handler, rl *Log, l *Limiter) {
	t.Helper()
	logs := NewLogs(LogSize, []LogSpec{{Name: "saldo", ShowText: showText}})
	rl = logs.For("saldo")
	rl.Record(Entry{
		At: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), Outcome: "answered", Model: "gemini/test-model",
		TokensIn: ptr(70), TokensOut: ptr(6), Millis: 812,
		Fields:   map[string]string{"counterparty": "<script>x</script>", "communication": "Voorschot <img src=x onerror=alert(1)>", "direction": "out"},
		AnswerID: "2", AnswerLabel: "Eten > Supermarkt", Options: 3,
	})
	day := func() time.Time { return time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC) }
	l = NewLimiter(filepath.Join(t.TempDir(), "limit.json"), day)
	for i := 0; i < 2; i++ {
		if err := l.Take("saldo", 300); err != nil {
			t.Fatal(err)
		}
	}
	clients := []Client{{Name: "saldo", Secret: testSecret, Profile: "saldo-categorise", DailyLimit: 300, ShowRequests: showText}}
	return NewUIHandler(logs, l, clients, testAddress), rl, l
}

// uiDo sends one request as the given remote address and returns the recorder.
func uiDo(h http.Handler, method, path, remote string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(`{"counterparty":"x"}`))
	req.RemoteAddr = remote
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestUIOnlyTheSupervisorGetsIn(t *testing.T) {
	if supervisorAddr != "172.30.32.2" {
		t.Fatalf("supervisorAddr = %q", supervisorAddr)
	}
	h, _, _ := uiRig(t, true)
	remotes := map[string]string{
		"loopback":               "127.0.0.1:50000",
		"another add-on":         "172.30.32.3:50000",
		"same prefix, longer":    "172.30.32.20:50000",
		"same prefix, longer II": "172.30.32.22:50000",
		"the host network":       "172.30.32.1:50000",
		"a LAN address":          "192.168.1.20:50000",
		"IPv6 loopback":          "[::1]:50000",
		"no port":                "172.30.32.2",
		"empty":                  "",
		"a name":                 "supervisor:50000",
	}
	paths := []struct{ method, path string }{
		{"GET", "/"}, {"GET", "/app.js"}, {"GET", "/app.css"}, {"GET", "/api/log"},
		{"GET", "/api/log?client=saldo"}, {"GET", "/api/log?client=nope"}, {"GET", "/api/log?client=a&client=b"}, // the guard answers before the parameter is read
		{"GET", "/nothing"}, {"POST", "/"}, {"POST", "/v1/choose"}, {"GET", "/healthz"},
	}
	for name, remote := range remotes {
		for _, p := range paths {
			rec := uiDo(h, p.method, p.path, remote, nil)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s %s %s from %s: %d, want 403", name, p.method, p.path, remote, rec.Code)
			}
			if body := rec.Body.String(); strings.Contains(body, "Voorschot") || strings.Contains(body, "script") || strings.Contains(body, "gemini") ||
				strings.Contains(body, "unknown_client") || strings.Contains(body, testAddress) || strings.Contains(body, "saldo") {
				t.Errorf("%s %s from %s: the 403 body holds data: %s", p.method, p.path, remote, body)
			}
		}
	}

	t.Run("no header makes a stranger the Supervisor", func(t *testing.T) {
		for _, hdr := range []map[string]string{
			{"X-Forwarded-For": "172.30.32.2"},
			{"X-Real-IP": "172.30.32.2"},
			{"Forwarded": "for=172.30.32.2"},
			{"X-Forwarded-For": "172.30.32.2", "X-Ingress-Path": "/api/hassio_ingress/abc", "X-Hass-Source": "core.ingress"},
		} {
			if rec := uiDo(h, "GET", "/api/log", "192.168.1.20:50000", hdr); rec.Code != http.StatusForbidden {
				t.Errorf("headers %v: %d, want 403", hdr, rec.Code)
			}
		}
	})

	t.Run("the Supervisor gets in whatever port it connects from", func(t *testing.T) {
		for _, remote := range []string{"172.30.32.2:1", "172.30.32.2:65535"} {
			if rec := uiDo(h, "GET", "/api/log", remote, nil); rec.Code != http.StatusOK {
				t.Errorf("%s: %d, want 200", remote, rec.Code)
			}
		}
	})
}

func TestUIServesThePageItsScriptItsStylesAndTheLog(t *testing.T) {
	h, _, _ := uiRig(t, true)
	routes := []struct{ path, contentType string }{
		{"/", "text/html"},
		{"/app.js", "javascript"},
		{"/app.css", "text/css; charset=utf-8"},
		{"/api/log", "application/json"},
	}
	for _, rt := range routes {
		rec := uiDo(h, "GET", rt.path, supervisor, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s: %d", rt.path, rec.Code)
			continue
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, rt.contentType) {
			t.Errorf("GET %s: Content-Type %q, want %q", rt.path, ct, rt.contentType)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("GET %s: Cache-Control %q", rt.path, got)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != wantCSP {
			t.Errorf("GET %s: CSP %q", rt.path, got)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("GET %s: X-Content-Type-Options %q", rt.path, got)
		}
		if rec.Body.Len() == 0 {
			t.Errorf("GET %s: empty body", rt.path)
		}
	}
	// Home Assistant shows the page in a frame, so nothing may forbid framing.
	rec := uiDo(h, "GET", "/", supervisor, nil)
	if rec.Header().Get("X-Frame-Options") != "" || strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors") {
		t.Errorf("the page forbids being framed: %v", rec.Header())
	}
}

func TestUIServesNothingElse(t *testing.T) {
	h, _, _ := uiRig(t, true)
	cases := []struct {
		method, path string
		want         int
	}{
		// not a route
		{"GET", "/index.html", 404}, {"GET", "/style.css", 404}, {"GET", "/favicon.ico", 404}, {"GET", "/api/", 404},
		{"GET", "/api/log/", 404}, {"GET", "/app.js/", 404}, {"GET", "/app.css/", 404}, {"GET", "/api/log.json", 404}, {"GET", "/ui/app.js", 404}, {"GET", "/ui/app.css", 404},
		{"GET", "/healthz", 404}, {"GET", "/v1/status", 404}, {"GET", "/v1/choose", 404}, {"POST", "/v1/choose", 404},
		{"GET", "/data/limit.json", 404},
		// a route, the wrong method
		{"POST", "/", 405}, {"PUT", "/", 405}, {"DELETE", "/app.js", 405}, {"POST", "/app.js", 405},
		{"POST", "/app.css", 405}, {"PUT", "/app.css", 405}, {"DELETE", "/app.css", 405},
		{"POST", "/api/log", 405}, {"PUT", "/api/log", 405}, {"DELETE", "/api/log", 405}, {"PATCH", "/api/log", 405},
	}
	for _, c := range cases {
		rec := uiDo(h, c.method, c.path, supervisor, map[string]string{"Authorization": "Bearer " + testSecret})
		if rec.Code != c.want {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, rec.Code, c.want)
		}
		if strings.Contains(rec.Body.String(), "choice") {
			t.Errorf("%s %s answered like a choose: %s", c.method, c.path, rec.Body)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: Cache-Control %q", c.method, c.path, rec.Header().Get("Cache-Control"))
		}
	}
}

func TestUILogJSON(t *testing.T) {
	t.Run("a hostile counterparty is a JSON string and nothing else", func(t *testing.T) {
		h, _, _ := uiRig(t, true)
		body := uiDo(h, "GET", "/api/log", supervisor, nil).Body.String()
		if strings.Contains(body, "<script>") || strings.Contains(body, "<img") || strings.Contains(body, "</") {
			t.Errorf("the JSON holds raw markup: %s", body)
		}
		var got struct {
			ShowText bool `json:"showText"`
			Entries  []struct {
				Fields                      map[string]string
				Outcome, Model, AnswerLabel string
				TokensIn, TokensOut         *int
				Millis                      int64
				Options                     int
			} `json:"entries"`
			Stats struct {
				CallsToday, DailyCap, Calls int
				Counts                      map[string]int
			} `json:"stats"`
		}
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, body)
		}
		e := got.Entries[0]
		if !got.ShowText || e.Fields["counterparty"] != "<script>x</script>" || e.Fields["communication"] != "Voorschot <img src=x onerror=alert(1)>" ||
			e.Outcome != "answered" || e.Model != "gemini/test-model" || e.AnswerLabel != "Eten > Supermarkt" ||
			*e.TokensIn != 70 || *e.TokensOut != 6 || e.Millis != 812 || e.Options != 3 {
			t.Errorf("entry = %+v", e)
		}
		if got.Stats.CallsToday != 2 || got.Stats.DailyCap != 300 || got.Stats.Calls != 1 || got.Stats.Counts["answered"] != 1 {
			t.Errorf("stats = %+v", got.Stats)
		}
	})

	t.Run("text off: the JSON has no text and says so", func(t *testing.T) {
		h, _, _ := uiRig(t, false)
		raw := uiDo(h, "GET", "/api/log", supervisor, nil).Body.String()
		// The profile's field names (fieldOrder) are no text of a call; what must be gone are the fields themselves.
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &m); err != nil || string(m["fieldOrder"]) != `["counterparty","communication","direction"]` {
			t.Fatalf("not the page JSON: %v %s", err, raw)
		}
		delete(m, "fieldOrder")
		b, _ := json.Marshal(m)
		body := string(b)
		for _, text := range []string{"script", "Voorschot", "Eten", "counterparty", "communication", "fields", "answerLabel"} {
			if strings.Contains(body, text) {
				t.Errorf("the JSON holds %q with the option off: %s", text, body)
			}
		}
		if !strings.Contains(body, `"showText":false`) || !strings.Contains(body, `"outcome":"answered"`) {
			t.Errorf("JSON = %s", body)
		}
	})

	t.Run("a call that went through the API shows up on the page", func(t *testing.T) {
		g := newRig(t, 5, reply(withUsage(`{"choice":"2"}`, `{"prompt_tokens":70,"completion_tokens":6}`)))
		g.withText()
		h := NewUIHandler(g.logs, g.l, g.clients, testAddress)
		g.choose(chooseJSON(t, nil))
		g.do(http.MethodPost, "/v1/choose", "wrong-token", "{}")
		code, body := uiGet(h, "/api/log")
		got := decodePage(t, code, body)
		if len(got.Entries) != 1 || got.Entries[0].Outcome != "answered" || got.Entries[0].Model != "custom/test-model" ||
			got.Entries[0].AnswerLabel != "Eten > Supermarkt" || *got.Entries[0].TokensIn != 70 {
			t.Errorf("entries = %+v", got.Entries)
		}
		// A 401 is counted once for the whole gateway, not in the client's own figures.
		if got.Stats.CallsToday != 1 || got.Stats.DailyCap != 5 || got.AuthFailed != 1 || len(got.Stats.Counts) != 1 || got.Stats.Counts["answered"] != 1 {
			t.Errorf("stats = %+v, authFailed %d", got.Stats, got.AuthFailed)
		}
	})
}

// uiGet asks the page's API for path as the Supervisor.
func uiGet(h http.Handler, path string) (int, string) {
	rec := uiDo(h, "GET", path, supervisor, nil)
	return rec.Code, rec.Body.String()
}

// pageJSON is what GET /api/log returns. It is declared here, not taken from the
// handler, so a wrong JSON key in the handler fails a test.
type pageJSON struct {
	Address    string   `json:"address"`
	AuthFailed int64    `json:"authFailed"`
	Clients    []string `json:"clients"`
	Client     string   `json:"client"`
	FieldOrder []string `json:"fieldOrder"`
	ShowText   bool     `json:"showText"`
	Entries    []Entry  `json:"entries"`
	Stats      Stats    `json:"stats"`
}

func decodePage(t *testing.T, code int, body string) pageJSON {
	t.Helper()
	var p pageJSON
	if code != http.StatusOK || json.Unmarshal([]byte(body), &p) != nil {
		t.Fatalf("got %d %s", code, body)
	}
	return p
}

// pageRig is two clients that have each made calls: alpha (cap 4) one call with
// "Alpha-tegenpartij", bravo (cap 9) two calls, one of them with a hostile
// communication. Both keep their text.
func pageRig(t *testing.T) (*rig, http.Handler) {
	t.Helper()
	g := clientsRig(t, twoClients(4, 9), reply(completion(`{"choice":"2"}`)))
	call := func(secret, cpty, comm string) {
		body := chooseJSON(t, func(r *ChooseRequest) { r.Fields["counterparty"], r.Fields["communication"] = cpty, comm })
		if code, got := g.do(http.MethodPost, "/v1/choose", secret, body); code != http.StatusOK {
			t.Fatalf("call as %s: %d %s", cpty, code, got)
		}
	}
	call(alphaSecret, "Alpha-tegenpartij", "Alpha-mededeling")
	call(bravoSecret, "Bravo-tegenpartij", "Voorschot "+hostileImg)
	call(bravoSecret, "Bravo-tegenpartij", "Tweede")
	return g, NewUIHandler(g.logs, g.l, g.clients, testAddress)
}

const hostileImg = `<img src=x onerror=alert(1)>`

func TestUIClientSelector(t *testing.T) {
	_, h := pageRig(t)
	wantClients := []string{"alpha", "bravo"}

	t.Run("no parameter: the first client", func(t *testing.T) {
		code, body := uiGet(h, "/api/log")
		got := decodePage(t, code, body)
		if got.Client != "alpha" || !slices.Equal(got.Clients, wantClients) || got.Address != testAddress || !got.ShowText {
			t.Errorf("page = %s", body)
		}
		if len(got.Entries) != 1 || got.Entries[0].Fields["counterparty"] != "Alpha-tegenpartij" {
			t.Errorf("entries = %+v", got.Entries)
		}
		// The stats are alpha's own: its limiter count and its cap.
		if got.Stats.CallsToday != 1 || got.Stats.DailyCap != 4 || got.Stats.Calls != 1 {
			t.Errorf("stats = %+v", got.Stats)
		}
		if strings.Contains(body, "Bravo") || strings.Contains(body, "Voorschot") {
			t.Errorf("bravo's text is in alpha's page: %s", body)
		}
		// The page learns the order of the profile's fields from the page data.
		if !slices.Equal(got.FieldOrder, []string{"counterparty", "communication", "direction"}) {
			t.Errorf("fieldOrder = %v", got.FieldOrder)
		}
		// The first client by name or by default is the same page.
		if _, named := uiGet(h, "/api/log?client=alpha"); named != body {
			t.Errorf("?client=alpha differs from no parameter:\n%s\n%s", named, body)
		}
		// A parameter that is not "client" changes nothing.
		if _, other := uiGet(h, "/api/log?other=1"); other != body {
			t.Errorf("an unrelated parameter changed the answer: %s", other)
		}
	})

	t.Run("?client=bravo: bravo only", func(t *testing.T) {
		code, body := uiGet(h, "/api/log?client=bravo")
		got := decodePage(t, code, body)
		if got.Client != "bravo" || !slices.Equal(got.Clients, wantClients) || got.Address != testAddress {
			t.Errorf("page = %s", body)
		}
		if len(got.Entries) != 2 || got.Entries[0].Fields["communication"] != "Tweede" || got.Entries[1].Fields["communication"] != "Voorschot "+hostileImg {
			t.Errorf("entries = %+v", got.Entries)
		}
		if got.Stats.CallsToday != 2 || got.Stats.DailyCap != 9 || got.Stats.Calls != 2 {
			t.Errorf("stats = %+v, want bravo's 2 of 9", got.Stats)
		}
		if strings.Contains(body, "Alpha") { // the selector lists "alpha" by name, no more
			t.Errorf("alpha's text is in bravo's page: %s", body)
		}
		// The hostile communication is JSON text: the angle brackets are escaped and decode to the same text.
		if strings.Contains(body, "<img") || strings.Contains(body, "<") || !strings.Contains(body, `Voorschot \u003cimg src=x onerror=alert(1)\u003e`) {
			t.Errorf("the page JSON holds raw markup or lost the text: %s", body)
		}
	})

	t.Run("a client's own text appears only on its own page", func(t *testing.T) {
		_, a := uiGet(h, "/api/log?client=alpha")
		_, b := uiGet(h, "/api/log?client=bravo")
		for _, s := range []string{"Alpha-tegenpartij", "Alpha-mededeling"} {
			if strings.Contains(b, s) || !strings.Contains(a, s) {
				t.Errorf("%q: on bravo's page %v, on alpha's page %v", s, strings.Contains(b, s), strings.Contains(a, s))
			}
		}
		for _, s := range []string{"Bravo-tegenpartij", "Tweede", "Voorschot"} {
			if strings.Contains(a, s) || !strings.Contains(b, s) {
				t.Errorf("%q: on alpha's page %v, on bravo's page %v", s, strings.Contains(a, s), strings.Contains(b, s))
			}
		}
		// Neither page holds a secret or the other's context.
		for _, s := range []string{alphaSecret, bravoSecret, "Bravo-context-text", testKey} {
			if strings.Contains(a, s) || strings.Contains(b, s) {
				t.Errorf("a page holds %q", s)
			}
		}
	})

	t.Run("a bad client parameter is always the same fixed error", func(t *testing.T) {
		const fixed = `{"error":"unknown_client"}` + "\n"
		queries := map[string]string{
			"empty":                       "?client=",
			"unknown":                     "?client=nope",
			"repeated":                    "?client=alpha&client=bravo",
			"repeated, same name":         "?client=alpha&client=alpha",
			"repeated, one empty":         "?client=alpha&client=",
			"a path":                      "?client=../alpha",
			"an escaped path":             "?client=..%2Falpha",
			"another case":                "?client=ALPHA",
			"a name and a space":          "?client=alpha%20",
			"a name and a NUL":            "?client=alpha%00",
			"a name and a newline":        "?client=alpha%0Abravo",
			"markup":                      "?client=%3Cscript%3Ealert(1)%3C/script%3E",
			"a bad escape":                "?client=%zz",
			"a semicolon":                 "?client=alpha;bravo",
			"300 characters":              "?client=" + strings.Repeat("a", 300),
			"41 characters":               "?client=" + strings.Repeat("a", 41),
			"300 characters, a real name": "?client=alpha" + strings.Repeat("a", 295),
			"a long repeated list":        "?client=alpha" + strings.Repeat("&client=alpha", 50),
		}
		for name, q := range queries {
			rec := uiDo(h, "GET", "/api/log"+q, supervisor, nil)
			if rec.Code != http.StatusBadRequest || rec.Body.String() != fixed {
				t.Errorf("%s (%.60s): got %d %.120s", name, q, rec.Code, rec.Body)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("%s: Content-Type %q", name, ct)
			}
			if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Content-Security-Policy") != wantCSP {
				t.Errorf("%s: the error lacks the page's headers: %v", name, rec.Header())
			}
		}
	})
}

func TestUIWithoutClients(t *testing.T) {
	newH := func(address string) http.Handler {
		return NewUIHandler(NewLogs(LogSize, nil), NewLimiter(filepath.Join(t.TempDir(), "limit.json"), time.Now), nil, address)
	}
	t.Run("an empty snapshot that still has the address", func(t *testing.T) {
		code, body := uiGet(newH(testAddress), "/api/log")
		got := decodePage(t, code, body)
		if got.Address != testAddress || got.Client != "" || len(got.Clients) != 0 || len(got.Entries) != 0 || got.Stats.Calls != 0 || got.AuthFailed != 0 {
			t.Errorf("page = %s", body)
		}
		for _, want := range []string{`"clients":[]`, `"entries":[]`, `"client":""`, `"address":"ha-box"`} {
			if !strings.Contains(body, want) {
				t.Errorf("the page JSON lacks %s: %s", want, body)
			}
		}
	})
	t.Run("a name is still unknown", func(t *testing.T) {
		if code, body := uiGet(newH(testAddress), "/api/log?client=saldo"); code != http.StatusBadRequest || body != `{"error":"unknown_client"}`+"\n" {
			t.Errorf("got %d %s", code, body)
		}
	})
	t.Run("an address that could not be read is an empty string", func(t *testing.T) {
		if _, body := uiGet(newH(""), "/api/log"); !strings.Contains(body, `"address":""`) {
			t.Errorf("page = %s", body)
		}
	})
}

// A failed sign-in belongs to no client: the page carries one gateway-wide number
// next to the address, and no client's snapshot changes by it.
func TestUIShowsFailedSignInsOnce(t *testing.T) {
	g, h := pageRig(t)
	pages := func() map[string]string {
		m := map[string]string{}
		for _, c := range g.clients {
			_, m[c.Name] = uiGet(h, "/api/log?client="+c.Name)
		}
		return m
	}
	// rest is the page without authFailed, as generic JSON.
	rest := func(body string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			t.Fatal(err)
		}
		if _, ok := m["authFailed"]; !ok {
			t.Fatalf("no top-level authFailed: %s", body)
		}
		delete(m, "authFailed")
		return m
	}

	before := pages()
	for name, body := range before {
		if got := decodePage(t, 200, body); got.AuthFailed != 0 || strings.Count(body, `"authFailed":0`) != 1 {
			t.Errorf("%s before: authFailed %d, want 0 (always present): %s", name, got.AuthFailed, body)
		}
	}
	for _, tok := range []string{"", "wrong-token-1", alphaSecret + "x", bravoSecret[:20]} {
		if code, _ := g.do(http.MethodPost, "/v1/choose", tok, chooseJSON(t, nil)); code != http.StatusUnauthorized {
			t.Fatalf("token %q: %d", tok, code)
		}
	}
	if code, _ := g.do(http.MethodGet, "/v1/status", "wrong-token-2", ""); code != http.StatusUnauthorized {
		t.Fatal("status with a wrong token was not refused")
	}

	after := pages()
	for name, body := range after {
		got := decodePage(t, 200, body)
		if got.AuthFailed != 5 || strings.Count(body, `"authFailed"`) != 1 {
			t.Errorf("%s: authFailed %d, appearing %d times, want 5 and once: %s", name, got.AuthFailed, strings.Count(body, `"authFailed"`), body)
		}
		// Nothing else on the page moved: not an entry, not a figure, not a count.
		if !reflect.DeepEqual(rest(before[name]), rest(body)) {
			t.Errorf("%s: a 401 changed the client's page:\nbefore %s\nafter  %s", name, before[name], body)
		}
		var generic struct {
			Entries []map[string]any `json:"entries"`
			Stats   struct {
				Counts map[string]int `json:"counts"`
			} `json:"stats"`
		}
		if err := json.Unmarshal([]byte(body), &generic); err != nil {
			t.Fatalf("%s: not JSON: %v\n%s", name, err, body)
		}
		for _, e := range generic.Entries {
			for k := range e {
				if strings.Contains(strings.ToLower(k), "auth") {
					t.Errorf("%s: an entry carries %q", name, k)
				}
			}
		}
		for k := range generic.Stats.Counts {
			if strings.Contains(k, "auth") {
				t.Errorf("%s: the stats count %q", name, k)
			}
		}
	}
}

func TestUIServesTheFirstClient(t *testing.T) {
	t.Run("the first client's log and cap", func(t *testing.T) {
		g := clientsRig(t, twoClients(4, 9), reply(completion(`{"choice":"2"}`)))
		g.do(http.MethodPost, "/v1/choose", alphaSecret, chooseJSON(t, func(r *ChooseRequest) { r.Fields["counterparty"] = "Alpha-tegenpartij" }))
		g.do(http.MethodPost, "/v1/choose", bravoSecret, chooseJSON(t, func(r *ChooseRequest) { r.Fields["counterparty"] = "Bravo-tegenpartij" }))
		g.do(http.MethodPost, "/v1/choose", bravoSecret, chooseJSON(t, nil))
		code, body := uiGet(NewUIHandler(g.logs, g.l, g.clients, testAddress), "/api/log")
		got := decodePage(t, code, body)
		if len(got.Entries) != 1 || got.Stats.CallsToday != 1 || got.Stats.DailyCap != 4 || strings.Contains(body, "Bravo") {
			t.Errorf("snapshot = %s", body)
		}
	})
}

// page returns the page, its script and its styles as the handler serves them.
func page(t *testing.T) (html, js, css string) {
	t.Helper()
	h, _, _ := uiRig(t, true)
	read := func(path string) string {
		b, _ := io.ReadAll(uiDo(h, "GET", path, supervisor, nil).Body)
		return string(b)
	}
	return read("/"), read("/app.js"), read("/app.css")
}

func TestUIScriptNeverBuildsHTML(t *testing.T) {
	_, js, _ := page(t)
	for _, sink := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "setAttribute(\"on", "srcdoc", "createContextualFragment", "DOMParser"} {
		if strings.Contains(js, sink) {
			t.Errorf("app.js uses %s: text from the log must only go in through textContent", sink)
		}
	}
	for _, sink := range []string{"innerText", "outerText", "createRange", "new Option(", "setAttribute(", "location", "document.cookie", "localStorage", "XMLHttpRequest", "WebSocket", "import("} {
		if strings.Contains(js, sink) {
			t.Errorf("app.js uses %s", sink)
		}
	}
	if !strings.Contains(js, "textContent") {
		t.Error("app.js does not use textContent")
	}
	// Also allow form controls and their built-in validation, never URL or event properties.
	// (No href, src, on... handler or markup property can be set from data.)
	for _, m := range regexp.MustCompile(`\.([A-Za-z_]\w*)\s*\+?=[^=>]`).FindAllStringSubmatch(js, -1) {
		if !slices.Contains([]string{"textContent", "className", "value", "hidden", "type", "checked", "disabled", "required", "pattern", "maxLength", "min", "max", "placeholder", "autocomplete", "readOnly", "open"}, m[1]) {
			t.Errorf("app.js assigns unexpected property .%s", m[1])
		}
	}
	// The selector's options and every line are made with createElement (el) and filled with text.
	if !strings.Contains(js, "document.createElement(tag)") || !strings.Contains(js, `el("option"`) {
		t.Error("app.js must build the options of the client selector with createElement and textContent")
	}
	// The styles are in app.css, applied by class: the script sets none itself.
	for _, style := range []string{"adoptedStyleSheets", "CSSStyleSheet", ".style.", "style=", "cssText", "<style"} {
		if strings.Contains(js, style) {
			t.Errorf("app.js sets styles itself (%s): they belong in app.css", style)
		}
	}
}

func TestUIUsesRelativeURLsOnly(t *testing.T) {
	html, js, css := page(t)
	// Ingress serves the page under a base path: a URL that starts with a slash leaves it.
	// (A string such as " / " is no URL: the slash must come right after the quote.)
	if re := regexp.MustCompile(`["'` + "`" + `]/`); re.MatchString(js) {
		t.Errorf("app.js has a string that starts with a slash: %q", re.FindString(js))
	}
	if re := regexp.MustCompile(`\b(src|href|action|data)\s*=\s*["']?/`); re.MatchString(html) {
		t.Errorf("the page has an absolute URL: %q", re.FindString(html))
	}
	for name, src := range map[string]string{"index.html": html, "app.js": js, "app.css": css} {
		if re := regexp.MustCompile(`(?i)https?://|\bwss?://|["'(]//`); re.MatchString(src) {
			t.Errorf("%s names an absolute URL: %q", name, re.FindString(src))
		}
	}
	// The stylesheet may reference no file at all today; if it ever does, only a relative one.
	if strings.Contains(strings.ToLower(css), "@import") {
		t.Error("app.css imports another file")
	}
	for _, m := range regexp.MustCompile(`(?i)url\(\s*["']?([^)"']*)`).FindAllStringSubmatch(css, -1) {
		if u := strings.TrimSpace(m[1]); strings.HasPrefix(u, "/") || strings.Contains(u, ":") {
			t.Errorf("app.css has a url() that leaves the base path: %q", u)
		}
	}
	if !strings.Contains(html, `src="./app.js"`) || !strings.Contains(html, `<link rel="stylesheet" href="./app.css">`) || !strings.Contains(js, `fetch("./api/log"`) {
		t.Error("the page must load ./app.js and ./app.css and the script must fetch ./api/log")
	}
	if strings.Contains(strings.ToLower(html), "<base") {
		t.Error("the page sets a <base>")
	}
}

// The CSP allows no inline style and no outside origin, and the page has to work offline.
func TestUIPageNeedsNothingFromOutside(t *testing.T) {
	html, js, css := page(t)
	for _, tag := range []string{"<style", " style=", "<img", "<iframe", "<form", "<object", "<embed", "@import", "url("} {
		if strings.Contains(strings.ToLower(html), tag) || strings.Contains(strings.ToLower(js), tag) {
			t.Errorf("the page or its script holds %q", tag)
		}
	}
	for _, tag := range []string{"<style", "style=", "<script"} {
		if strings.Contains(strings.ToLower(css), tag) {
			t.Errorf("app.css holds %q", tag)
		}
	}
	// The one thing the page loads besides its script is its own stylesheet.
	if links := regexp.MustCompile(`(?i)<link\b[^>]*>`).FindAllString(html, -1); len(links) != 1 || links[0] != `<link rel="stylesheet" href="./app.css">` {
		t.Errorf("the page must have exactly one link, to ./app.css: %v", links)
	}
	for _, inline := range []string{"onclick=", "onload=", "javascript:"} {
		if strings.Contains(strings.ToLower(html), inline) {
			t.Errorf("the page holds an inline script (%q), which the CSP refuses", inline)
		}
	}
	if scripts := regexp.MustCompile(`(?i)<script\b[^>]*>`).FindAllString(html, -1); len(scripts) != 1 || strings.Contains(html, "<script>") {
		t.Errorf("the page must have exactly one script tag, with a src: %v", scripts)
	}
}

func TestUIProjectFlows(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	stub := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("bad provider body")
			return
		}
		if req.Model == "first" {
			close(started)
			<-finish
		}
		io.WriteString(w, completion(req.Model))
	})
	cfg := Config{Provider: "custom", BaseURL: stub.BaseURL, Model: "first"}
	s := projectStore(t, cfg)
	l := NewLimiter(filepath.Join(t.TempDir(), "limit"), time.Now)
	ui := s.UI(l, testAddress)
	body := `{"id":"demo","name":"Mijn huis","daily_limit":5,"root":{"kind":"chat","provider":"custom","model":"first"}}`
	if w := adminPost(ui, "create", s.token, body); w.Code != 200 {
		t.Fatalf("create: %d", w.Code)
	}
	tok := s.token
	const test = `{"id":"demo","message":"test"}`
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- adminPost(ui, "test", tok, test) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(finish)
		t.Fatal("no model call")
	}
	change := adminPost(ui, "update", tok, strings.Replace(body, "first", "second", 1))
	close(finish)
	late := <-done
	if change.Code != 200 || late.Code != 200 || !strings.Contains(late.Body.String(), `"model":"first"`) {
		t.Fatalf("model change: %d late: %s", change.Code, late.Body)
	}
	if w := adminPost(ui, "test", tok, test); w.Code != 403 {
		t.Fatal("replayed test on a different model")
	}
	again, err := OpenProjects(s.path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	w := adminPost(again.UI(l, testAddress), "test", again.token, test)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"reply":"second"`) {
		t.Fatalf("wrong route after reload: %s", w.Body)
	}
	html, js, css := page(t)
	for _, label := range []string{"Projecten", "Lokale modellen", "Cloudmodellen", "Testchat", "Aanvragen", "Nieuw project"} {
		if !strings.Contains(html+js, label) {
			t.Errorf("missing UI: %s", label)
		}
	}
	if !strings.Contains(css, "#166534") {
		t.Error("missing green brand")
	}
}

func TestUIPageShape(t *testing.T) {
	html, js, css := page(t)
	for _, want := range []string{`lang="nl"`, `name="viewport"`, "width=device-width", `name="color-scheme"`} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html lacks %s", want)
		}
	}
	if !strings.Contains(css, "prefers-color-scheme: dark") { // follows the system light/dark
		t.Error("app.css has no dark scheme")
	}
	for _, want := range []string{
		"Tekst staat uit", // the line in place of the texts
		"10000",           // refreshes every 10 s
		"Vernieuwen",
		"showText",
		"Vul dit in als host bij je toepassing.", // the hostname of the gateway, and what to do with it
		"poort 8099 staat vast",                  // the port is not part of what is entered
		"Zie de documentatie, stap 6, voor de hostnaam.", // the sentence when the hostname could not be read
		"Mislukte aanmeldingen",                          // the one gateway-wide count of 401s
		"onbekend",                                       // a hostname that could not be read
		"authFailed", "fieldOrder", "address", "clients",
	} {
		if !strings.Contains(js, want) && !strings.Contains(html, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// Every outcome the add-on records per client has a Dutch label.
	for _, outcome := range []string{outAnswered, outNone, outRejected, outDailyLimit, outProviderError, outTimeout, outMCP, kindBadRequest} {
		if !strings.Contains(js, outcome) {
			t.Errorf("app.js has no label for %q", outcome)
		}
	}
	// What became of a call to an application's tool, and the parts of a question.
	for _, want := range []string{lookupRefused + ":", lookupError + ":", lookupEmpty + ":", lookupTooLarge + ":", lookupFailed + ":",
		"MCP-aanroepen", `field("Systeemprompt", prompt`, "De systeemprompt is te lang.", "e.lookups", "e.instructions"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	// Who fills in an MCP address has to know where the data goes and who can read along.
	for _, want := range []string{
		"Tijdens een vraag haalt Home AI gegevens op bij deze toepassing en stuurt die naar het gekozen model. Bij een cloudmodel verlaten ze je huis.",
		"Beheerders van Home Assistant kunnen de vragen, de antwoorden en wat het model opvroeg lezen, ook van andere gebruikers van de toepassing. De opgevraagde gegevens zelf staan er niet bij.",
		"mcp_url:", "mcp_address:", "De dagelijkse limiet werd bereikt tijdens deze vraag.",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	// A 401 belongs to no client: it is no chip of a client's figures.
	if strings.Contains(js, "auth_failed") {
		t.Error("app.js shows auth_failed as a per-client figure")
	}
	// The page is generic: what a client picks from is an option, never a category (that is Saldo's word).
	for name, src := range map[string]string{"index.html": html, "app.js": js} {
		if strings.Contains(strings.ToLower(src), "categor") {
			t.Errorf("%s says category: the page must say optie/opties", name)
		}
	}
	if !strings.Contains(js, "Het model koos geen optie.") || !strings.Contains(js, `" opties"`) {
		t.Error("app.js must call what was offered options")
	}
	// The sentence under the hostname is replaced when the hostname is unknown.
	if !strings.Contains(html, `id="addrhint"`) || !strings.Contains(js, `getElementById("addrhint")`) {
		t.Error(`the sentence under the hostname needs id="addrhint" and a script that sets it when the hostname is empty`)
	}
	// A late 400 for an earlier request must not wipe a client chosen since: the reset is only for the current request.
	if !strings.Contains(js, "r.status === 400 && asked === current") || strings.Contains(js, "if (r.status === 400) current") {
		t.Error("app.js must reset the chosen client on a 400 only when the request is still the current one")
	}
	// The selector is one labelled select in the page; its options come from the script.
	if strings.Count(html, "<select") != 1 || !strings.Contains(html, `<label for="client">`) || !strings.Contains(html, `<select id="client">`) {
		t.Error("the page needs one <select id=\"client\"> with a label")
	}
	if strings.Contains(html, "<option") {
		t.Error("the options of the selector are made by the script, not written in the page")
	}
}

// An icon the script asks for is a template in the page; a missing one would stop the script.
func TestUIIconsExist(t *testing.T) {
	html, js, _ := page(t)
	names := regexp.MustCompile(`"([a-z]+)"`)
	used := 0
	for _, call := range regexp.MustCompile(`\bicon\(([^()]*)\)`).FindAllStringSubmatch(js, -1) {
		for _, m := range names.FindAllStringSubmatch(call[1], -1) {
			used++
			if !strings.Contains(html, `<template id="icon-`+m[1]+`">`) {
				t.Errorf("index.html has no icon %q", m[1])
			}
		}
	}
	if used == 0 {
		t.Error("app.js uses no icons")
	}
}
