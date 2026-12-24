package gateway

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"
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
	s := &Projects{logs: logs}
	for _, c := range clients {
		s.accounts = append(s.accounts, account{client: c, log: logs.For(c.Name)})
	}
	return s.UI(l, address)
}

func (s *Projects) UI(l *Limiter, address string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", serveBytes("text/html; charset=utf-8", indexHTML))
	mux.HandleFunc("GET /app.js", serveBytes("text/javascript; charset=utf-8", appJS))
	mux.HandleFunc("GET /app.css", serveBytes("text/css; charset=utf-8", appCSS))
	mux.HandleFunc("GET /api/log", func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		defer s.mu.RUnlock()
		clients := make([]Client, len(s.accounts))
		names := make([]string, len(s.accounts))
		for i, a := range s.accounts {
			clients[i], names[i] = a.client, a.client.Name
		}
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
		var log *Log
		if a := s.find(sel.Name); a != nil {
			log = a.log
		}
		writeJSON(w, http.StatusOK, pageData{
			Address: address, AuthFailed: s.logs.AuthFailures(), Clients: names, Client: sel.Name, FieldOrder: order,
			Snapshot: log.Snapshot(used, max),
		})
	})
	if s.path != "" {
		mux.HandleFunc("GET /api/state", s.state)
		mux.HandleFunc("POST /api/{action}", func(w http.ResponseWriter, r *http.Request) {
			s.manage(w, r, l)
		})
	}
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

type projectView struct {
	Project
	Legacy bool     `json:"legacy"`
	Active *Feature `json:"active,omitempty"`
}

func (s *Projects) state(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	projects := make([]projectView, 0, len(s.accounts))
	for _, a := range s.accounts {
		v := projectView{Project: a.project, Legacy: a.legacy}
		if a.legacy {
			v.Active = &a.v1
		}
		projects = append(projects, v)
	}
	keys := map[string]bool{}
	for _, name := range []string{"gemini", "openai"} {
		keys[name] = s.key(s.data, name) != ""
	}
	var custom map[string]any
	if s.cfg.Provider == "custom" {
		p, _ := s.cfg.Build()
		custom = map[string]any{"model": p.Model, "external": p.LeavesNetwork}
	}
	prs := slices.Sorted(maps.Keys(profiles))
	writeJSON(w, 200, map[string]any{"token": s.token, "projects": projects, "providers": keys, "custom": custom, "profiles": prs, "local": s.local.list(), "engine": s.local.engineView()})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(&struct{}{}) == io.EOF
}

func (s *Projects) manage(w http.ResponseWriter, r *http.Request, l *Limiter) {
	if r.PathValue("action") == "test" {
		s.testChat(w, r, l)
		return
	}
	s.writes.Lock()
	defer s.writes.Unlock()
	if !s.authorized(r) {
		writeJSON(w, 403, map[string]string{"error": "refresh"})
		return
	}
	result := map[string]string{}
	var err error
	switch action := r.PathValue("action"); action {
	case "plan", "install", "remove", "remove_engine":
		var req struct {
			ID      string `json:"id"`
			Confirm string `json:"confirm"`
		}
		if !decodeBody(w, r, &req) || action == "remove" && req.ID == "" || action == "remove_engine" && req.ID != "" {
			err = errors.New("bad model")
			break
		}
		switch action {
		case "plan":
			var p installPlan
			p, err = s.local.plan(r.Context(), req.ID)
			if err == nil {
				writeJSON(w, 200, p)
				return
			}
		case "install":
			err = s.local.install(req.ID, req.Confirm)
		default:
			err = s.removeLocal(req.ID)
		}
	case "create", "update":
		var project Project
		if !decodeBody(w, r, &project) {
			err = errors.New("bad project")
			break
		}
		if action == "create" {
			result["secret"], err = s.create(project)
		} else {
			err = s.put(project)
		}
		if err == nil {
			if unknown := s.unlisted(r.Context(), project.ID); len(unknown) > 0 {
				result["unknown"] = strings.Join(unknown, ", ")
			}
		}
	case "secret":
		var req struct {
			ID string `json:"id"`
		}
		if !decodeBody(w, r, &req) {
			err = errors.New("bad project")
			break
		}
		result["secret"], err = s.rotate(req.ID)
	case "provider":
		var req struct{ Provider, Action, Key string }
		if !decodeBody(w, r, &req) {
			err = errors.New("bad provider")
			break
		}
		err = s.changeKey(r.Context(), req.Provider, req.Action, strings.TrimSpace(req.Key))
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": "provider"})
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		code := "not_saved"
		switch {
		case errors.Is(err, errMCPAddress):
			code = "mcp_address"
		case errors.Is(err, errEngine):
			code = "engine"
		case errors.Is(err, errCurrent):
			code = "current"
		case errors.Is(err, errPlan):
			code = "plan"
		case errors.Is(err, errBusy):
			code = "busy"
		case errors.Is(err, errAssigned):
			code = "assigned"
		case errors.Is(err, syscall.ENOSPC):
			code = "no_space"
		}
		writeJSON(w, 400, map[string]string{"error": code})
		return
	}
	writeJSON(w, 200, result)
}

func (s *Projects) authorized(r *http.Request) bool {
	return r.Header.Get("Content-Type") == "application/json" && r.Header.Get("X-Home-AI") == s.token && http.NewCrossOriginProtection().Check(r) == nil
}

func (s *Projects) testChat(w http.ResponseWriter, r *http.Request, l *Limiter) {
	var req struct {
		ID      string    `json:"id"`
		Feature featureID `json:"feature"`
		Message string    `json:"message"`
		History []turn    `json:"history"`
	}
	if !decodeBody(w, r, &req) || !validMessage(req.Message) || len(req.History) > 3 || slices.ContainsFunc(req.History, func(pair turn) bool {
		return !validMessage(pair.Message) || len(pair.Reply) > 8192 || strings.TrimSpace(pair.Reply) == ""
	}) {
		writeJSON(w, 400, map[string]string{"error": "bad_request"})
		return
	}
	s.mu.RLock()
	a, ok := s.find(req.ID), s.authorized(r)
	s.mu.RUnlock()
	if !ok || a == nil {
		writeJSON(w, 403, map[string]string{"error": "refresh"})
		return
	}
	f, p := a.resolve(string(req.Feature), "")
	if p == nil {
		writeJSON(w, 400, map[string]string{"error": "off"})
		return
	}
	// A test may include a cold local model start; other Ingress actions keep their short deadline.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(75 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		writeJSON(w, 500, map[string]string{"error": "internal"})
		return
	}
	h := handler{l: l, log: slog.Default()}
	h.runChat(w, r, a.client, p, f.ID, nil, f.system(""), req.Message, req.History, nil)
}

func (s *Projects) changeKey(ctx context.Context, name, action, key string) error {
	if name != "gemini" && name != "openai" {
		return errors.New("unsupported provider")
	}
	switch action {
	case "check", "save":
		if action == "check" && key == "" {
			key = s.key(s.data, name)
		}
		if key == "" || len(key) > 4096 || strings.ContainsAny(key, "\r\n") {
			return errors.New("invalid key")
		}
		p, err := Preset(name, key, "check", "")
		if err != nil {
			return err
		}
		if err = p.checkKey(ctx); err != nil || action == "check" {
			return err
		}
	case "remove":
		key = ""
	default:
		return errors.New("unsupported action")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.data
	d.Keys = maps.Clone(d.Keys)
	d.Keys[name] = key
	return s.publish(d)
}

// unlisted returns the cloud models of a project that their provider does not
// list, so a typo shows when saving rather than at the first question. It only
// warns: a list that cannot be read says nothing about a model. The caller holds
// s.writes.
func (s *Projects) unlisted(ctx context.Context, id string) []string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second) // inside the page server's write deadline
	defer cancel()
	s.mu.RLock()
	a := s.find(id)
	s.mu.RUnlock()
	lists := map[string][]string{}
	var unknown []string
	for _, p := range a.models {
		if p.Name != "gemini" && p.Name != "openai" {
			continue
		}
		list, asked := lists[p.Name]
		if !asked {
			list, _ = p.modelIDs(ctx)
			lists[p.Name] = list
		}
		if len(list) > 0 && !slices.Contains(list, strings.TrimPrefix(p.Model, "models/")) {
			unknown = append(unknown, p.Model)
		}
	}
	slices.Sort(unknown)
	return slices.Compact(unknown)
}

func (p Provider) checkKey(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	_, err := p.modelIDs(ctx)
	return err
}

// modelIDs is the provider's model list, without the "models/" that Gemini may
// put before an id.
func (p Provider) modelIDs(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", p.BaseURL+"/models", nil)
	if err != nil {
		return nil, errUnreachable
	}
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	resp, err := p.Client.Do(req)
	if err != nil {
		return nil, failure(err)
	}
	defer resp.Body.Close()
	var out struct{ Data []struct{ ID string } }
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out) != nil || len(out.Data) == 0 {
		return nil, errUnreadable
	}
	ids := make([]string, len(out.Data))
	for i, m := range out.Data {
		ids[i] = strings.TrimPrefix(m.ID, "models/")
	}
	return ids, nil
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
