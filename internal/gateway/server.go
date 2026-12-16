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
	want [sha256.Size]byte // hash of the shared secret
	open bool              // false when no secret is configured: nobody gets in
	p    *Provider         // nil means the add-on is off
	l    *Limiter
	log  *slog.Logger
	rl   *Log // the request log for the page; nil keeps none
}

// NewHandler serves GET /healthz (no token, no data), GET /v1/status and POST
// /v1/classify. The two /v1 routes need the shared secret as a bearer token.
// A nil p means the add-on is switched off; l must be set whenever p is.
// Responses and log lines never hold the key, the secret or any row text:
// the log gets the path, the status code and a candidate count. rl is the
// request log behind the Ingress page (nil: none): every call that reaches the
// provider step or is refused with 429 goes into it, a 401 and a 400 are only counted.
func NewHandler(secret string, p *Provider, l *Limiter, log *slog.Logger, rl *Log) http.Handler {
	h := &handler{want: sha256.Sum256([]byte(secret)), open: secret != "", p: p, l: l, log: log, rl: rl}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /v1/status", h.authed(h.status))
	mux.HandleFunc("POST /v1/classify", h.authed(h.classify))
	return mux
}

// authed checks the bearer token. Both sides are hashed first, so the compare
// takes the same time whatever the length of the token that was sent.
func (h *handler) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		got := sha256.Sum256([]byte(tok))
		if !ok || !h.open || subtle.ConstantTimeCompare(got[:], h.want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			h.rl.Count(kindAuthFailed)
			h.send(w, r, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

func (h *handler) status(w http.ResponseWriter, r *http.Request) {
	st := struct {
		Enabled       bool   `json:"enabled"`
		Provider      string `json:"provider"`
		Model         string `json:"model"`
		LeavesNetwork bool   `json:"leavesNetwork"`
		Ready         bool   `json:"ready"`
	}{}
	if h.p != nil {
		st.Enabled, st.Provider, st.Model, st.LeavesNetwork, st.Ready = true, h.p.Name, h.p.Model, h.p.LeavesNetwork, true
	}
	h.send(w, r, http.StatusOK, st)
}

func (h *handler) classify(w http.ResponseWriter, r *http.Request) {
	if h.p == nil {
		h.send(w, r, http.StatusServiceUnavailable, "off")
		return
	}
	var req Request
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	// The second Decode must hit EOF: it refuses a second object and any
	// padding that pushes the body over the cap.
	if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF || !valid(req) {
		h.rl.Count(kindBadRequest)
		h.send(w, r, http.StatusBadRequest, "bad_request", "candidates", len(req.Candidates))
		return
	}
	// The log entry for this call; Log.Record decides which of the text it keeps.
	e := Entry{
		Direction: req.Direction, Model: h.p.Name + "/" + h.p.Model, Candidates: len(req.Candidates),
		Counterparty: req.Counterparty, Communication: req.Communication,
	}
	if err := h.l.Take(); err != nil {
		if errors.Is(err, ErrDailyLimit) {
			e.At, e.Outcome = time.Now(), outDailyLimit
			h.rl.Record(e)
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
		h.rl.Record(e)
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
		for _, c := range req.Candidates {
			if c.ID == id {
				e.AnswerPath = c.Path
			}
		}
	}
	h.rl.Record(e)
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
// with the status code and the extra counts in attrs, never any text of the call.
func (h *handler) send(w http.ResponseWriter, r *http.Request, code int, body any, attrs ...any) {
	if msg, ok := body.(string); ok {
		body = map[string]string{"error": msg}
	}
	writeJSON(w, code, body)
	level := slog.LevelInfo
	if code >= 500 {
		level = slog.LevelWarn
	}
	h.log.Log(r.Context(), level, "request", append([]any{"path", r.URL.Path, "status", code}, attrs...)...)
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(body)
}
