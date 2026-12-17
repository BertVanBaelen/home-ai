package gateway

import (
	_ "embed"
	"net"
	"net/http"
	"net/url"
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

// pageData is what GET /api/log returns: the gateway's own hostname, the one figure
// that belongs to no client, the clients to choose from, and the snapshot of the
// chosen client only.
type pageData struct {
	Address    string   `json:"address"`    // the gateway's hostname (the port is always 8099), "" when it is not known
	AuthFailed int64    `json:"authFailed"` // failed sign-ins of the whole gateway: a number, never a header or token
	Clients    []string `json:"clients"`    // the names, in the order of the options
	Client     string   `json:"client"`     // the chosen one, "" when there are no clients
	FieldOrder []string `json:"fieldOrder"` // the field names of the chosen client's profile, in profile order
	Snapshot            // showText, entries and stats of the chosen client
}

// NewUIHandler serves the request log page for Home Assistant Ingress: GET /
// (the page), GET /app.js (its script), GET /app.css (its styles) and GET
// /api/log (the page data as JSON), and nothing else: no choose route, no health
// check. Every caller but the Supervisor's address gets 403 before anything else
// happens; the address is the host part of the connection, never a header.
//
// GET /api/log?client=<name> shows that client; with no client parameter it shows
// the first. A name that is not a client, an empty or repeated parameter or a
// query that does not parse is 400 {"error":"unknown_client"}, always the same
// body: the value is never echoed. address is the gateway's own hostname as a
// client is to enter it, without the port, which is fixed at 8099 ("" when it is
// not known). l must be set.
func NewUIHandler(logs *Logs, l *Limiter, clients []Client, address string) http.Handler {
	// A copy, so a later change to the caller's slice cannot change a live handler.
	clients = append([]Client(nil), clients...)
	names := make([]string, len(clients))
	for i, c := range clients {
		names[i] = c.Name
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", serveBytes("text/html; charset=utf-8", indexHTML))
	mux.HandleFunc("GET /app.js", serveBytes("text/javascript; charset=utf-8", appJS))
	mux.HandleFunc("GET /app.css", serveBytes("text/css; charset=utf-8", appCSS))
	mux.HandleFunc("GET /api/log", func(w http.ResponseWriter, r *http.Request) {
		sel, ok := selectClient(clients, r.URL.RawQuery)
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown_client"})
			return
		}
		order := []string{}
		if pr, ok := LookupProfile(sel.Profile); ok {
			for _, f := range pr.Fields {
				order = append(order, f.Name)
			}
		}
		used, max := l.Today(sel.Name, sel.DailyLimit)
		writeJSON(w, http.StatusOK, pageData{
			Address: address, AuthFailed: logs.AuthFailures(), Clients: names, Client: sel.Name, FieldOrder: order,
			Snapshot: logs.For(sel.Name).Snapshot(used, max),
		})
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

// selectClient is the client the query asks for: the first one when it has no
// client parameter, the zero Client (an empty snapshot) when there are no clients
// either. ok is false for a name that is not a client, an empty or repeated
// parameter and a query that does not parse: where the query is broken the
// parameter cannot be trusted either.
func selectClient(clients []Client, rawQuery string) (c Client, ok bool) {
	q, err := url.ParseQuery(rawQuery)
	v := q["client"]
	switch {
	case err != nil || len(v) > 1:
		return Client{}, false
	case len(v) == 1:
		for _, c := range clients {
			if c.Name == v[0] {
				return c, true
			}
		}
		return Client{}, false
	case len(clients) > 0:
		return clients[0], true
	}
	return Client{}, true
}
