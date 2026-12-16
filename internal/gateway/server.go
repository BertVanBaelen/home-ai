package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxBodyBytes  = 64 << 10 // cap on a classify request body
	maxCandidates = 500
	maxPathRunes  = 200
)

type handler struct {
	clients []Client
	hashes  [][sha256.Size]byte // hashes[i] is the hash of clients[i].Secret
	p       *Provider           // nil means the add-on is off
	l       *Limiter
	log     *slog.Logger
	logs    *Logs // the request log of each client, for the page; nil keeps none
}

type clientKey struct{}

// NewHandler serves GET /healthz (no token, no data), GET /v1/status and POST
// /v1/classify. The two /v1 routes need a client's secret as a bearer token;
// with no clients nobody gets in. A nil p means the add-on is switched off; l
// must be set. Responses and log lines never hold the key, a secret or any
// text of a call: the log gets the path, the status code, the client's name and
// an option count. logs holds each client's request log behind the Ingress page
// (nil: none): every call that reaches the provider step or is refused with 429
// goes into the caller's log, a 400 is only counted there.
func NewHandler(clients []Client, p *Provider, l *Limiter, log *slog.Logger, logs *Logs) http.Handler {
	h := &handler{clients: clients, p: p, l: l, log: log, logs: logs}
	for _, c := range clients {
		h.hashes = append(h.hashes, sha256.Sum256([]byte(c.Secret)))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /v1/status", h.authed(h.status))
	mux.HandleFunc("POST /v1/classify", h.authed(h.classify))
	return mux
}

// authed resolves the bearer token to a client and puts it in the request
// context. The token is hashed so every compare takes the same time whatever
// its length, and it is compared with every client's hash without leaving
// early, so the response time does not tell which entry matched.
func (h *handler) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		got := sha256.Sum256([]byte(tok))
		match := -1
		for i := range h.hashes {
			match = subtle.ConstantTimeSelect(subtle.ConstantTimeCompare(got[:], h.hashes[i][:]), i, match)
		}
		if !ok || tok == "" || match < 0 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			// The caller is nobody's: every client's page counts the failure, no text is kept.
			for _, name := range h.logs.Names() {
				h.logs.For(name).Count(kindAuthFailed)
			}
			h.send(w, r, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), clientKey{}, &h.clients[match])))
	}
}

// caller is the client authed put in the context, nil before authentication.
func caller(r *http.Request) *Client {
	c, _ := r.Context().Value(clientKey{}).(*Client)
	return c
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
	if h.p != nil {
		st.Enabled, st.Provider, st.Model, st.LeavesNetwork, st.Ready = true, h.p.Name, h.p.Model, h.p.LeavesNetwork, true
	}
	pr, _ := LookupProfile(c.Profile)
	st.Kind = pr.Kind
	st.Limit.UsedToday, st.Limit.PerDay = h.l.Today(c.Name, c.DailyLimit)
	h.send(w, r, http.StatusOK, st)
}

func (h *handler) classify(w http.ResponseWriter, r *http.Request) {
	if h.p == nil {
		h.send(w, r, http.StatusServiceUnavailable, "off")
		return
	}
	c := caller(r)
	rl := h.logs.For(c.Name)
	var req Request
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	// The second Decode must hit EOF: it refuses a second object and any
	// padding that pushes the body over the cap.
	if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF || !valid(req) {
		rl.Count(kindBadRequest)
		h.send(w, r, http.StatusBadRequest, "bad_request", "candidates", len(req.Candidates))
		return
	}
	// The log entry for this call; Log.Record decides which of the text it keeps.
	e := Entry{
		Model: h.p.Name + "/" + h.p.Model, Options: len(req.Candidates),
		Fields: map[string]string{"counterparty": req.Counterparty, "communication": req.Communication, "direction": req.Direction},
	}
	if err := h.l.Take(c.Name, c.DailyLimit); err != nil {
		if errors.Is(err, ErrDailyLimit) {
			e.At, e.Outcome = time.Now(), outDailyLimit
			rl.Record(e)
			h.send(w, r, http.StatusTooManyRequests, "daily_limit")
		} else {
			h.send(w, r, http.StatusInternalServerError, "internal")
		}
		return
	}
	e.At = time.Now()
	id, rejected, usage, err := h.p.Classify(r.Context(), req)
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
		h.send(w, r, http.StatusBadGateway, "provider", "candidates", len(req.Candidates))
		return
	}
	var ans struct {
		CategoryID *int64 `json:"categoryId"`
	}
	switch {
	case rejected:
		e.Outcome = outRejected
	case id == 0:
		e.Outcome = outNone
	default:
		ans.CategoryID, e.Outcome, e.AnswerID = &id, outAnswered, strconv.FormatInt(id, 10)
		for _, cand := range req.Candidates {
			if cand.ID == id {
				e.AnswerLabel = cand.Path
			}
		}
	}
	rl.Record(e)
	h.send(w, r, http.StatusOK, ans, "candidates", len(req.Candidates))
}

// valid holds what the adapter does not check: the shape a caller may send.
func valid(r Request) bool {
	if (r.Direction != "in" && r.Direction != "out") || len(r.Candidates) == 0 || len(r.Candidates) > maxCandidates {
		return false
	}
	seen := make(map[int64]bool, len(r.Candidates))
	for _, c := range r.Candidates {
		// A duplicate ID would make a duplicate enum value in the provider schema.
		if c.ID <= 0 || seen[c.ID] || utf8.RuneCountInString(c.Path) > maxPathRunes {
			return false
		}
		seen[c.ID] = true
	}
	return true
}

// send writes body as JSON (a string becomes {"error": body}) and logs one line
// with the status code, the caller's name once known and the extra counts in
// attrs, never any text of the call.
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
