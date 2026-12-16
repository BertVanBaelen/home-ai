package gateway

import (
	_ "embed"
	"net"
	"net/http"
)

// supervisorAddr is the address Home Assistant's Supervisor connects from when it
// proxies Ingress. The page answers nobody else: port 8100 is not published, but
// every add-on on Home Assistant's internal network can reach it.
const supervisorAddr = "172.30.32.2"

// uiCSP lets the page load its own script and stylesheet and fetch its own API,
// nothing else. style-src 'self' refuses an inline style block and a style
// attribute, so the styles come from /app.css.
const uiCSP = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'"

//go:embed ui/index.html
var indexHTML []byte

//go:embed ui/app.js
var appJS []byte

//go:embed ui/app.css
var appCSS []byte

// NewUIHandler serves the request log page for Home Assistant Ingress: GET /
// (the page), GET /app.js (its script), GET /app.css (its styles) and GET
// /api/log (the snapshot as JSON), and nothing else: no classify route, no health check. Every caller but the
// Supervisor's address gets 403 before anything else happens; the address is the
// host part of the connection, never a header. l must be set.
func NewUIHandler(logs *Logs, l *Limiter, clients []Client) http.Handler {
	// shortcut: the page shows the first client only, with no clients an empty snapshot; Task 5 adds a client selector.
	var first Client
	if len(clients) > 0 {
		first = clients[0]
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", serveBytes("text/html; charset=utf-8", indexHTML))
	mux.HandleFunc("GET /app.js", serveBytes("text/javascript; charset=utf-8", appJS))
	mux.HandleFunc("GET /app.css", serveBytes("text/css; charset=utf-8", appCSS))
	mux.HandleFunc("GET /api/log", func(w http.ResponseWriter, r *http.Request) {
		used, max := l.Today(first.Name, first.DailyLimit)
		writeJSON(w, http.StatusOK, logs.For(first.Name).Snapshot(used, max))
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if host, _, err := net.SplitHostPort(r.RemoteAddr); err != nil || host != supervisorAddr {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		// The log holds what strangers wrote: nothing is cached, nothing runs but our own script.
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", uiCSP)
		h.Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func serveBytes(contentType string, b []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Write(b)
	}
}
