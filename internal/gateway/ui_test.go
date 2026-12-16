package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	supervisor = "172.30.32.2:48123" // a request as the Supervisor's Ingress proxy makes it
	wantCSP    = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'"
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
	return NewUIHandler(logs, l, clients), rl, l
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
		{"GET", "/nothing"}, {"POST", "/"}, {"POST", "/v1/classify"}, {"GET", "/healthz"},
	}
	for name, remote := range remotes {
		for _, p := range paths {
			rec := uiDo(h, p.method, p.path, remote, nil)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s %s %s from %s: %d, want 403", name, p.method, p.path, remote, rec.Code)
			}
			if body := rec.Body.String(); strings.Contains(body, "Voorschot") || strings.Contains(body, "script") || strings.Contains(body, "gemini") {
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
		{"GET", "/healthz", 404}, {"GET", "/v1/status", 404}, {"GET", "/v1/classify", 404}, {"POST", "/v1/classify", 404},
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
		if strings.Contains(rec.Body.String(), "categoryId") {
			t.Errorf("%s %s answered like a classify: %s", c.method, c.path, rec.Body)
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
		body := uiDo(h, "GET", "/api/log", supervisor, nil).Body.String()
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
		g := newRig(t, 5, reply(withUsage(`{"categoryId":"2"}`, `{"prompt_tokens":70,"completion_tokens":6}`)))
		g.withText()
		h := NewUIHandler(g.logs, g.l, g.clients)
		g.classify(classifyJSON(t, nil))
		g.do(http.MethodPost, "/v1/classify", "wrong-token", "{}")
		var got Snapshot
		if err := json.Unmarshal(uiDo(h, "GET", "/api/log", supervisor, nil).Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Entries) != 1 || got.Entries[0].Outcome != "answered" || got.Entries[0].Model != "custom/test-model" ||
			got.Entries[0].AnswerLabel != "Eten > Supermarkt" || *got.Entries[0].TokensIn != 70 {
			t.Errorf("entries = %+v", got.Entries)
		}
		if got.Stats.CallsToday != 1 || got.Stats.DailyCap != 5 || got.Stats.Counts["auth_failed"] != 1 {
			t.Errorf("stats = %+v", got.Stats)
		}
	})
}

func TestUIServesTheFirstClient(t *testing.T) {
	t.Run("the first client's log and cap", func(t *testing.T) {
		g := clientsRig(t, twoClients(4, 9), reply(completion(`{"categoryId":"2"}`)))
		g.do(http.MethodPost, "/v1/classify", alphaSecret, classifyJSON(t, func(r *Request) { r.Counterparty = "Alpha-tegenpartij" }))
		g.do(http.MethodPost, "/v1/classify", bravoSecret, classifyJSON(t, func(r *Request) { r.Counterparty = "Bravo-tegenpartij" }))
		g.do(http.MethodPost, "/v1/classify", bravoSecret, classifyJSON(t, nil))
		body := uiDo(NewUIHandler(g.logs, g.l, g.clients), "GET", "/api/log", supervisor, nil).Body.String()
		var got Snapshot
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Entries) != 1 || got.Stats.CallsToday != 1 || got.Stats.DailyCap != 4 || strings.Contains(body, "Bravo") {
			t.Errorf("snapshot = %s", body)
		}
	})
	t.Run("no clients: an empty snapshot", func(t *testing.T) {
		h := NewUIHandler(NewLogs(LogSize, nil), NewLimiter(filepath.Join(t.TempDir(), "limit.json"), time.Now), nil)
		rec := uiDo(h, "GET", "/api/log", supervisor, nil)
		var got Snapshot
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || len(got.Entries) != 0 || got.Stats.Calls != 0 {
			t.Errorf("got %d %s", rec.Code, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), `"entries":[]`) {
			t.Errorf("entries is not an empty array: %s", rec.Body)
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
	if !strings.Contains(js, "textContent") {
		t.Error("app.js does not use textContent")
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
		"Tekst staat uit (show_requests)", // the line in place of the texts
		"10000",                           // refreshes every 10 s
		"Vernieuwen",
		"showText",
	} {
		if !strings.Contains(js, want) && !strings.Contains(html, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// Every outcome the add-on records has a Dutch label.
	for _, outcome := range []string{outAnswered, outNone, outRejected, outDailyLimit, outProviderError, outTimeout, kindAuthFailed, kindBadRequest} {
		if !strings.Contains(js, outcome) {
			t.Errorf("app.js has no label for %q", outcome)
		}
	}
}
