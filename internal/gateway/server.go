package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxBodyBytes  = 64 << 10 // cap on a choose request body
	maxIDLen      = 64       // an option id: 1 to 64 characters from A-Za-z0-9_.:-
	maxLabelRunes = 200      // an option label, refused (not clipped) above this
)

type handler struct {
	projects *Projects
	l        *Limiter
	log      *slog.Logger
	logs     *Logs // the request log of each client, for the page; nil keeps none
}

type clientKey struct{}

// NewHandler serves GET /healthz (no token, no data), GET /v1/status and POST
// /v1/choose. The two /v1 routes need a client's secret as a bearer token;
// with no clients nobody gets in. A nil p means the add-on is switched off; l
// must be set. Responses and log lines never hold the key, a secret or any
// text of a call: the log gets the path, the status code, the client's name, an
// option count, for a chat with an application's tools the number of model calls
// and the names of the tools, and, for a 500 or 502, the kind of failure (a fixed
// phrase, see send). logs holds each client's request log behind the Ingress page
// (nil: none): every call that reaches the provider step or is refused with 429
// goes into the caller's log, a 400 is only counted there, and a 401 is counted
// once for the gateway (logs.AuthFailures), in no client's log.
func NewHandler(clients []Client, p *Provider, l *Limiter, log *slog.Logger, logs *Logs) http.Handler {
	// A copy, so a later change to the caller's slice cannot change a live handler.
	s := &Projects{logs: logs}
	for _, c := range clients {
		s.accounts = append(s.accounts, account{client: c, hash: sha256.Sum256([]byte(c.Secret)), p: p, legacy: true, log: logs.For(c.Name)})
	}
	return s.Handler(l, log)
}

func (h *handler) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /v1/status", h.authed(h.status))
	mux.HandleFunc("POST /v1/choose", h.authed(h.choose))
	mux.HandleFunc("POST /v2/choose", h.authed(h.v2Choose))
	mux.HandleFunc("POST /v2/chat", h.authed(h.v2Chat))
	return mux
}

// authed resolves the bearer token to a client and puts it in the request
// context. The token is hashed so every compare takes the same time whatever
// its length, and it is compared with every client's hash without leaving
// early, so the response time does not tell which entry matched.
func (h *handler) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		a := h.projects.authenticate(tok)
		if !ok || tok == "" || a == nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			// The caller is nobody's: one gateway-wide number, in no client's log.
			h.logs.CountAuthFailure()
			h.send(w, r, http.StatusUnauthorized, "unauthorized")
			return
		}
		if !a.legacy && strings.Contains(r.Pattern, " /v1/") {
			h.send(w, r, 403, "forbidden")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), clientKey{}, a)))
	}
}

// caller is the client authed put in the context, nil before authentication.
func caller(r *http.Request) *Client {
	a, _ := r.Context().Value(clientKey{}).(*account)
	if a == nil {
		return nil
	}
	return &a.client
}

// status describes the gateway and the caller only, never another client.
func (h *handler) status(w http.ResponseWriter, r *http.Request) {
	c := caller(r)
	type limit struct {
		PerDay    int `json:"perDay"`
		UsedToday int `json:"usedToday"`
	}
	st := struct {
		Contract      int    `json:"contract"`
		Enabled       bool   `json:"enabled"`
		Ready         bool   `json:"ready"`
		Provider      string `json:"provider"`
		Model         string `json:"model"`
		LeavesNetwork bool   `json:"leavesNetwork"`
		Client        string `json:"client"`
		Profile       string `json:"profile"`
		Kind          Kind   `json:"kind"`
		Limit         limit  `json:"limit"`
	}{Contract: 1, Client: c.Name, Profile: c.Profile}
	if p := r.Context().Value(clientKey{}).(*account).p; p != nil {
		st.Enabled, st.Provider, st.Model, st.LeavesNetwork, st.Ready = true, p.Name, p.Model, p.LeavesNetwork, true
		if p.local != nil {
			st.Ready = p.local.ready(p.Model)
		}
	}
	pr, _ := LookupProfile(c.Profile)
	st.Kind = pr.Kind
	st.Limit.UsedToday, st.Limit.PerDay = h.l.Today(c.Name, c.DailyLimit)
	h.send(w, r, http.StatusOK, st)
}

func (h *handler) choose(w http.ResponseWriter, r *http.Request) {
	a := r.Context().Value(clientKey{}).(*account)
	if a.p == nil {
		h.send(w, r, http.StatusServiceUnavailable, "off")
		return
	}
	var req ChooseRequest
	if !decodeBody(w, r, &req) {
		a.log.Count(kindBadRequest)
		h.send(w, r, 400, "bad_request", "options", len(req.Options))
		return
	}
	h.runChoose(w, r, a.p, a.v1.ID, req)
}

type featureID string

func (id *featureID) UnmarshalJSON(raw []byte) error {
	var v string
	if *id != "" || json.Unmarshal(raw, &v) != nil || !clientName.MatchString(v) {
		return errors.New("invalid feature")
	}
	*id = featureID(v)
	return nil
}

func (h *handler) v2Choose(w http.ResponseWriter, r *http.Request) {
	a := r.Context().Value(clientKey{}).(*account)
	var req struct {
		Feature featureID `json:"feature"`
		ChooseRequest
	}
	if !decodeBody(w, r, &req) {
		a.log.Count(kindBadRequest)
		h.send(w, r, 400, "bad_request")
		return
	}
	f, p := a.resolve(string(req.Feature), KindChoose)
	if p == nil {
		h.send(w, r, 403, "forbidden")
		return
	}
	h.runChoose(w, r, p, f.ID, req.ChooseRequest)
}

func (h *handler) runChoose(w http.ResponseWriter, r *http.Request, p *Provider, feature string, req ChooseRequest) {
	a := r.Context().Value(clientKey{}).(*account)
	c := caller(r)
	pr, ok := LookupProfile(c.Profile)
	if !ok { // LoadConfig refuses an unknown profile, so only a hand-built client gets here
		h.send(w, r, http.StatusInternalServerError, "internal")
		return
	}
	rl := a.log
	if !validChoose(pr, req) {
		rl.Count(kindBadRequest)
		h.send(w, r, http.StatusBadRequest, "bad_request", "options", len(req.Options))
		return
	}
	// From here the fields are what the provider will get (the profile's own, clipped);
	// the log entry holds the same, and Log.Record decides which of the text it keeps.
	req.Fields = pr.clipFields(req.Fields)
	e := Entry{Feature: feature, Model: p.Name + "/" + p.Model, Options: len(req.Options), Fields: req.Fields}
	if err := h.l.Take(c.Name, c.DailyLimit); err != nil {
		if errors.Is(err, ErrDailyLimit) {
			e.At, e.Outcome = time.Now(), outDailyLimit
			rl.Record(e)
			h.send(w, r, http.StatusTooManyRequests, "daily_limit")
		} else {
			// The error names the counter file (limit-<n>.tmp in the data folder) and the OS reason, nothing of the call.
			h.send(w, r, http.StatusInternalServerError, "internal", "error", err.Error())
		}
		return
	}
	// The call is counted from here: a rejected or failed answer still used it.
	e.At = time.Now()
	choice, rejected, usage, err := p.Choose(r.Context(), pr, c.Context, req)
	e.Millis, e.TokensIn, e.TokensOut = time.Since(e.At).Milliseconds(), usage.In, usage.Out
	if err != nil {
		// The adapter folds a cancelled context into "unreachable", so look at
		// the request itself: a client that went away is not a provider outage.
		if errors.Is(r.Context().Err(), context.Canceled) {
			return
		}
		e.Outcome = outProviderError
		if errors.Is(err, errTimeout) {
			e.Outcome = outTimeout
		}
		rl.Record(e)
		// err is one of the adapter's fixed phrases or "provider returned status N": it never holds provider text.
		h.send(w, r, http.StatusBadGateway, "provider", "options", len(req.Options), "error", err.Error())
		return
	}
	// The answer is an offered id or null, nothing else: Choose has checked it.
	var ans struct {
		Choice *string `json:"choice"`
	}
	switch {
	case rejected:
		e.Outcome = outRejected
	case choice == "":
		e.Outcome = outNone
	default:
		ans.Choice, e.Outcome, e.AnswerID = &choice, outAnswered, choice
		for _, o := range req.Options {
			if o.ID == choice {
				e.AnswerLabel = o.Label
			}
		}
	}
	rl.Record(e)
	h.send(w, r, http.StatusOK, ans, "options", len(req.Options))
}

// questionToken is what an application sends along so that its own MCP server
// knows whose question it is. It is a header value later on, hence the strict form.
type questionToken string

var questionTokenForm = regexp.MustCompile(`^[A-Za-z0-9_-]{20,200}$`)

func (q *questionToken) UnmarshalJSON(raw []byte) error {
	var v string
	if *q != "" || json.Unmarshal(raw, &v) != nil || !questionTokenForm.MatchString(v) {
		return errors.New("invalid token")
	}
	*q = questionToken(v)
	return nil
}

func (h *handler) v2Chat(w http.ResponseWriter, r *http.Request) {
	a := r.Context().Value(clientKey{}).(*account)
	var req struct {
		Feature      featureID     `json:"feature"`
		Instructions string        `json:"instructions"`
		Message      string        `json:"message"`
		MCPToken     questionToken `json:"mcp_token"`
	}
	if !decodeBody(w, r, &req) || !validMessage(req.Message) || req.Instructions != "" && !validMessage(req.Instructions) {
		a.log.Count(kindBadRequest)
		h.send(w, r, 400, "bad_request")
		return
	}
	f, p := a.resolve(string(req.Feature), KindChat)
	if p == nil || req.MCPToken != "" && a.mcp == "" {
		h.send(w, r, 403, "forbidden")
		return
	}
	var app *mcpClient
	if req.MCPToken != "" {
		app = &mcpClient{url: a.mcp, token: string(req.MCPToken), http: newClient()}
	}
	h.runChat(w, r, a.client, p, f.ID, a.log, f.system(req.Instructions), req.Message, nil, app)
}

func validMessage(message string) bool {
	return len(message) <= 4096 && strings.TrimSpace(message) != ""
}

// runChat answers one chat. With app the model may look things up in the
// application that asks, and history is not used.
func (h *handler) runChat(w http.ResponseWriter, r *http.Request, c Client, p *Provider, id string, rl *Log, instructions, message string, history []turn, app *mcpClient) {
	e := Entry{At: time.Now(), Feature: id, Model: p.Name + "/" + p.Model, Question: message, Instructions: instructions}
	var refused error // by the daily limit, or because the count could not be saved
	take := func() error {
		refused = h.l.Take(c.Name, c.DailyLimit)
		return refused
	}
	var reply string
	var used toolUse
	var err error
	if app != nil {
		reply, used, err = p.chatWithTools(r.Context(), instructions, message, *app, take)
	} else if err = take(); err == nil {
		e.At = time.Now()
		reply, used.Usage, err = p.chat(r.Context(), instructions, message, history)
	}
	e.TokensIn, e.TokensOut, e.ModelCalls, e.Lookups = used.In, used.Out, used.Calls, used.Lookups
	if app != nil || refused == nil {
		e.Millis = time.Since(e.At).Milliseconds()
	}
	var attrs []any
	if app != nil {
		attrs = []any{"model_calls", used.Calls, "tools", used.names()}
	}
	switch {
	case errors.Is(refused, ErrDailyLimit):
		e.Outcome = outDailyLimit
		rl.Record(e)
		h.send(w, r, 429, "daily_limit", attrs...)
		return
	case refused != nil:
		h.send(w, r, 500, "internal", attrs...)
		return
	case err != nil && app != nil && errors.Is(r.Context().Err(), context.Canceled):
		// Nothing failed, but the model calls until here count: the log has to show them.
		h.send(w, r, 499, "stopped", attrs...)
		return
	case errors.Is(err, errMCP):
		e.Outcome = outMCP
		rl.Record(e)
		h.send(w, r, 502, "mcp", append(attrs, "error", err.Error())...)
		return
	case err != nil:
		e.Outcome = outProviderError
		if errors.Is(err, errTimeout) {
			e.Outcome = outTimeout
		}
		rl.Record(e)
		h.send(w, r, 502, "provider", append(attrs, "error", err.Error())...)
		return
	}
	e.Reply, e.Outcome = reply, outAnswered
	rl.Record(e)
	result := map[string]string{"reply": reply}
	if caller(r) == nil {
		result["provider"], result["model"], result["feature"] = p.Name, p.Model, id
	}
	h.send(w, r, 200, result, attrs...)
}

// validChoose holds what the adapter does not check: the shape a caller may send
// for the client's profile. The field texts are not checked for length: they are
// clipped, never refused.
func validChoose(pr Profile, r ChooseRequest) bool {
	if len(r.Fields) != len(pr.Fields) {
		return false
	}
	for _, f := range pr.Fields {
		v, ok := r.Fields[f.Name]
		if !ok || (len(f.Enum) > 0 && !slices.Contains(f.Enum, v)) {
			return false
		}
	}
	if len(r.Options) == 0 || len(r.Options) > pr.MaxOptions {
		return false
	}
	seen := make(map[string]bool, len(r.Options))
	for _, o := range r.Options {
		// A duplicate id would make a duplicate enum value in the provider schema, and
		// "none" is the model's own way to say that nothing fits.
		if !validOptionID(o.ID) || o.ID == "none" || seen[o.ID] || utf8.RuneCountInString(o.Label) > maxLabelRunes {
			return false
		}
		seen[o.ID] = true
	}
	return true
}

// validOptionID is 1 to 64 characters from A-Za-z0-9_.:- and nothing else (no
// space, no newline, nothing outside ASCII).
func validOptionID(id string) bool {
	if len(id) < 1 || len(id) > maxIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_.:-", c) >= 0) {
			return false
		}
	}
	return true
}

// send writes body as JSON (a string becomes {"error": body}) and logs one line
// with the status code, the caller's name once known and the extra counts in
// attrs. attrs hold counts and, for a failure, an error whose text is fixed (an
// adapter phrase, a status number, a file path), never any text of the call, the
// provider or a secret.
func (h *handler) send(w http.ResponseWriter, r *http.Request, code int, body any, attrs ...any) {
	if msg, ok := body.(string); ok {
		body = map[string]string{"error": msg}
	}
	writeJSON(w, code, body)
	level := slog.LevelInfo
	if code >= 500 {
		level = slog.LevelWarn
	}
	head := []any{"path", r.URL.Path, "status", code}
	if c := caller(r); c != nil {
		head = append(head, "client", c.Name)
	}
	h.log.Log(r.Context(), level, "request", append(head, attrs...)...)
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(body)
}
