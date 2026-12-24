package gateway

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// LogSize is how many calls the request log of each client keeps for the page.
const LogSize = 200

// Each logged text is cut: a field of a choice at what a profile sends of it, a
// text of a chat at more. A system prompt is never longer than its two parts of
// 4096 bytes, so it is kept whole.
const (
	logTextRunes = 200
	logChatRunes = 2000
)

// The outcomes of a call, as they appear in the log and on the page.
const (
	outAnswered      = "answered"       // the provider picked an offered option
	outNone          = "none"           // the provider answered "none"
	outRejected      = "rejected"       // the provider answered something that is no offered id
	outDailyLimit    = "daily_limit"    // refused with 429, the provider was not called
	outProviderError = "provider_error" // the provider failed
	outTimeout       = "timeout"        // the provider did not answer in time
	outMCP           = "mcp_error"      // the application's own MCP server could not be used
)

// kindBadRequest is a refused request that is counted in its client's log and never
// listed. A failed sign-in (401) is no client's: see Logs.CountAuthFailure.
const kindBadRequest = "bad_request"

// What the model got instead of a result, by what went wrong with a Lookup.
const (
	lookupRefused  = "refused"   // the application refused the call
	lookupError    = "error"     // the tool reported an error, in its own words
	lookupEmpty    = "empty"     // no text
	lookupTooLarge = "too_large" // more text than the model may get
	lookupFailed   = "failed"    // no usable answer: this ended the question
)

// Lookup is one call to a tool of the application that asks. What the tool gave
// is a person's data and is never kept, only its size.
type Lookup struct {
	Tool      string `json:"tool"`
	Arguments string `json:"arguments,omitempty"` // JSON written by the model, a text-bearing field
	Problem   string `json:"problem,omitempty"`   // empty: the model got a result
	Bytes     int    `json:"bytes,omitempty"`     // of the application's text that the model got
	Millis    int64  `json:"millis"`
}

// Entry is one call. The text-bearing fields (Question, Instructions, Reply,
// Fields, AnswerID, AnswerLabel, Options, a Lookup's Arguments) are empty when
// the log keeps no text.
type Entry struct {
	Feature      string `json:"feature,omitempty"`
	Question     string `json:"question,omitempty"`
	Instructions string `json:"instructions,omitempty"` // the system prompt of a chat: the feature's and the application's
	Reply        string `json:"reply,omitempty"`

	At        time.Time `json:"at"`
	Outcome   string    `json:"outcome"`
	Model     string    `json:"model"` // provider/model
	TokensIn  *int      `json:"tokensIn,omitempty"`
	TokensOut *int      `json:"tokensOut,omitempty"`
	Millis    int64     `json:"millis"` // the provider call only, 0 when it was not made

	Fields      map[string]string `json:"fields,omitempty"` // the call's fields by name
	AnswerID    string            `json:"answerId,omitempty"`
	AnswerLabel string            `json:"answerLabel,omitempty"`
	Options     int               `json:"options,omitempty"` // how many options were offered

	// A chat that may look things up in the application.
	ModelCalls int      `json:"modelCalls,omitempty"`
	Lookups    []Lookup `json:"lookups,omitempty"` // in order
}

// Stats are the figures since the add-on started. They hold no text.
type Stats struct {
	CallsToday int            `json:"callsToday"` // from the limiter, which survives a restart
	DailyCap   int            `json:"dailyCap"`
	Calls      int            `json:"calls"` // calls that reached the provider
	AvgMillis  int64          `json:"avgMillis"`
	MaxMillis  int64          `json:"maxMillis"`
	TokensIn   int            `json:"tokensIn"`
	TokensOut  int            `json:"tokensOut"`
	NoUsage    int            `json:"noUsage"` // answers that came without a full usage figure
	Counts     map[string]int `json:"counts"`  // per outcome, plus bad_request
}

// Snapshot is what the page shows.
type Snapshot struct {
	ShowText bool    `json:"showText"`
	Entries  []Entry `json:"entries"` // newest first
	Stats    Stats   `json:"stats"`
}

// Log is the request log of one client: the last LogSize calls and the figures
// since start, in memory only. A nil *Log ignores everything and has an empty
// snapshot, so "no log" needs no checks.
type Log struct {
	showText bool

	mu        sync.Mutex
	ring      []Entry // grows to its size, then the oldest slot is overwritten
	size      int
	next      int // the slot the next entry takes once the ring is full
	calls     int
	sumMillis int64
	maxMillis int64
	tokensIn  int
	tokensOut int
	noUsage   int
	counts    map[string]int
}

// NewLog keeps the last size calls (at least one). Only when showText is true
// does it keep what the row said.
func NewLog(size int, showText bool) *Log {
	return &Log{showText: showText, size: max(size, 1), counts: map[string]int{}}
}

// Record adds one call. It is the one place that decides what text is kept: with
// showText off every text-bearing field is dropped here, with it on each field
// is copied and cut, so no caller can leak or bloat.
func (l *Log) Record(e Entry) {
	if l == nil {
		return
	}
	e.Lookups = slices.Clone(e.Lookups)
	if l.showText {
		for i := range e.Lookups {
			e.Lookups[i].Arguments = clipRunes(e.Lookups[i].Arguments, logChatRunes)
		}
		fields := make(map[string]string, len(e.Fields))
		for k, v := range e.Fields {
			fields[k] = clipRunes(v, logTextRunes)
		}
		e.Fields = fields
		e.Question, e.Reply = clipRunes(e.Question, logChatRunes), clipRunes(e.Reply, logChatRunes)
	} else {
		for i := range e.Lookups {
			e.Lookups[i].Arguments = ""
		}
		e.Fields, e.AnswerID, e.AnswerLabel, e.Options = nil, "", "", 0
		e.Question, e.Instructions, e.Reply = "", "", ""
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.ring) < l.size {
		l.ring = append(l.ring, e)
	} else {
		l.ring[l.next] = e
		l.next = (l.next + 1) % l.size
	}
	l.counts[e.Outcome]++
	if (e.Outcome == outDailyLimit || e.Outcome == outMCP) && e.ModelCalls == 0 {
		return // the provider was never asked: no duration, no tokens
	}
	l.calls++
	l.sumMillis += e.Millis
	l.maxMillis = max(l.maxMillis, e.Millis)
	if e.Outcome == outAnswered || e.Outcome == outNone || e.Outcome == outRejected {
		if e.TokensIn != nil {
			l.tokensIn += *e.TokensIn
		}
		if e.TokensOut != nil {
			l.tokensOut += *e.TokensOut
		}
		if e.TokensIn == nil || e.TokensOut == nil {
			l.noUsage++
		}
	}
}

// Count notes a refused request that is not listed: kind is bad_request,
// anything else is ignored.
func (l *Log) Count(kind string) {
	if l == nil || kind != kindBadRequest {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.counts[kind]++
}

// Snapshot copies the entries (newest first) and the figures. today and dailyCap
// come from the limiter and are passed through.
func (l *Log) Snapshot(today, dailyCap int) Snapshot {
	if l == nil {
		l = NewLog(1, false)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	s := Snapshot{ShowText: l.showText, Entries: make([]Entry, 0, len(l.ring))}
	// Before the ring is full next is 0, so the newest is the last slot.
	for i := range l.ring {
		s.Entries = append(s.Entries, l.ring[(l.next-1-i+len(l.ring))%len(l.ring)])
	}
	s.Stats = Stats{
		CallsToday: today, DailyCap: dailyCap, Calls: l.calls, MaxMillis: l.maxMillis,
		TokensIn: l.tokensIn, TokensOut: l.tokensOut, NoUsage: l.noUsage, Counts: make(map[string]int, len(l.counts)),
	}
	if l.calls > 0 {
		s.Stats.AvgMillis = l.sumMillis / int64(l.calls)
	}
	for k, v := range l.counts {
		s.Stats.Counts[k] = v
	}
	return s
}

// LogSpec names a client's log and whether it keeps the text of each call.
type LogSpec struct {
	Name     string
	ShowText bool
}

// Logs holds one request log per client, so no client's calls reach another's.
type Logs struct {
	names  []string
	byName map[string]*Log

	// authFailed counts failed sign-ins (401) for the whole gateway: the caller is no
	// client, so it is in none of the logs above and counting it takes none of their locks.
	authFailed atomic.Int64
}

// NewLogs makes one log of size entries for each spec.
func NewLogs(size int, specs []LogSpec) *Logs {
	ls := &Logs{byName: make(map[string]*Log, len(specs))}
	for _, s := range specs {
		ls.names = append(ls.names, s.Name)
		ls.byName[s.Name] = NewLog(size, s.ShowText)
	}
	return ls
}

// CountAuthFailure counts one failed sign-in. It is a number only: no text of the
// request is kept, and no client's log or figures change by it. A nil *Logs ignores it.
func (ls *Logs) CountAuthFailure() {
	if ls != nil {
		ls.authFailed.Add(1)
	}
}

// AuthFailures is the number of failed sign-ins since start, for the page.
func (ls *Logs) AuthFailures() int64 {
	if ls == nil {
		return 0
	}
	return ls.authFailed.Load()
}

// For returns the log of that client, nil (which ignores everything) for an
// unknown name or a nil *Logs.
func (ls *Logs) For(name string) *Log {
	if ls == nil {
		return nil
	}
	return ls.byName[name]
}

// Names lists the clients in the order of the specs.
func (ls *Logs) Names() []string {
	if ls == nil {
		return nil
	}
	return append([]string(nil), ls.names...)
}
