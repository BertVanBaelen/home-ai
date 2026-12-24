package gateway

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func ptr(n int) *int { return &n }

func TestLogKeepsTheNewest200(t *testing.T) {
	if LogSize != 200 {
		t.Fatalf("LogSize = %d, want 200", LogSize)
	}
	t.Run("fewer than the ring holds, newest first", func(t *testing.T) {
		l := NewLog(LogSize, false)
		for i := 1; i <= 3; i++ {
			l.Record(Entry{Outcome: "answered", Millis: int64(i)})
		}
		s := l.Snapshot(0, 0)
		if len(s.Entries) != 3 || s.Entries[0].Millis != 3 || s.Entries[1].Millis != 2 || s.Entries[2].Millis != 1 {
			t.Fatalf("entries = %+v", s.Entries)
		}
	})
	t.Run("the ring wraps", func(t *testing.T) {
		l := NewLog(LogSize, false)
		for i := 0; i < 250; i++ {
			l.Record(Entry{Outcome: "answered", Millis: int64(i)})
		}
		s := l.Snapshot(0, 0)
		if len(s.Entries) != 200 {
			t.Fatalf("len = %d, want 200", len(s.Entries))
		}
		for i, e := range s.Entries {
			if want := int64(249 - i); e.Millis != want {
				t.Fatalf("entry %d has Millis %d, want %d (newest first, oldest 50 dropped)", i, e.Millis, want)
			}
		}
		// The figures cover every call since the add-on started, not only the ring.
		if s.Stats.Calls != 250 || s.Stats.Counts["answered"] != 250 {
			t.Errorf("stats = %+v, want 250 calls", s.Stats)
		}
	})
	t.Run("exactly full, then one more", func(t *testing.T) {
		l := NewLog(4, false)
		for i := 1; i <= 4; i++ {
			l.Record(Entry{Millis: int64(i)})
		}
		if s := l.Snapshot(0, 0); s.Entries[0].Millis != 4 || s.Entries[3].Millis != 1 {
			t.Fatalf("full ring = %+v", s.Entries)
		}
		l.Record(Entry{Millis: 5})
		s := l.Snapshot(0, 0)
		if len(s.Entries) != 4 || s.Entries[0].Millis != 5 || s.Entries[3].Millis != 2 {
			t.Fatalf("after one more = %+v", s.Entries)
		}
	})
	t.Run("a size below one still holds one", func(t *testing.T) {
		l := NewLog(0, false)
		l.Record(Entry{Millis: 1})
		l.Record(Entry{Millis: 2})
		if s := l.Snapshot(0, 0); len(s.Entries) != 1 || s.Entries[0].Millis != 2 {
			t.Fatalf("entries = %+v", s.Entries)
		}
	})
}

func TestLogText(t *testing.T) {
	full := Entry{
		At: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), Outcome: "answered", Model: "custom/m",
		TokensIn: ptr(70), TokensOut: ptr(6), Millis: 812,
		Fields:   map[string]string{"counterparty": "Bakkerij Jan", "communication": "Brood", "direction": "out"},
		AnswerID: "7", AnswerLabel: "Eten > Brood", Options: 3,
	}

	full.Question, full.Reply, full.Instructions = "Slept well?", "Yes, like a rose.", "Answer in Dutch."
	full.Lookups = []Lookup{{Tool: "days", Arguments: `{"from":"monday"}`, Bytes: 40, Millis: 12}}

	t.Run("off: no text field survives, everything else does", func(t *testing.T) {
		l := NewLog(10, false)
		l.Record(full)
		s := l.Snapshot(0, 0)
		if s.ShowText {
			t.Error("ShowText is true with the option off")
		}
		got := s.Entries[0]
		if got.Fields != nil || got.AnswerID != "" || got.AnswerLabel != "" || got.Options != 0 {
			t.Errorf("text kept with the option off: %+v", got)
		}
		want := full
		if got.Outcome != want.Outcome || got.Model != want.Model || got.Millis != want.Millis ||
			!got.At.Equal(want.At) || *got.TokensIn != 70 || *got.TokensOut != 6 {
			t.Errorf("entry = %+v, want %+v", got, want)
		}
		if len(got.Lookups) != 1 || got.Lookups[0] != (Lookup{Tool: "days", Bytes: 40, Millis: 12}) || full.Lookups[0].Arguments == "" {
			t.Errorf("lookups = %+v, the caller's own %+v", got.Lookups, full.Lookups)
		}
		raw, _ := json.Marshal(s)
		for _, text := range []string{"Bakkerij", "Brood", "Eten", "fields", "direction", "answerLabel", "options", "Slept", "rose", "Dutch", "monday"} {
			if strings.Contains(string(raw), text) {
				t.Errorf("the JSON holds %q with the option off: %s", text, raw)
			}
		}
	})

	t.Run("on: the text is kept as received", func(t *testing.T) {
		l := NewLog(10, true)
		l.Record(full)
		s := l.Snapshot(0, 0)
		e := s.Entries[0]
		if !s.ShowText || e.Fields["counterparty"] != "Bakkerij Jan" || e.Fields["communication"] != "Brood" || e.Fields["direction"] != "out" ||
			e.AnswerID != "7" || e.AnswerLabel != "Eten > Brood" || e.Options != 3 {
			t.Errorf("snapshot = %+v", s)
		}
		// The log keeps its own copy of the fields: a later change by the caller does not reach it.
		full.Fields["counterparty"] = "changed"
		if l.Snapshot(0, 0).Entries[0].Fields["counterparty"] != "Bakkerij Jan" {
			t.Error("the caller's map is shared with the log")
		}
		full.Fields["counterparty"] = "Bakkerij Jan"
	})

	t.Run("on: each text is cut at 200 characters", func(t *testing.T) {
		l := NewLog(10, true)
		long := full
		long.Fields = map[string]string{"counterparty": strings.Repeat("é", 500), "communication": strings.Repeat("x", 10000)}
		l.Record(long)
		got := l.Snapshot(0, 0).Entries[0].Fields
		if utf8.RuneCountInString(got["counterparty"]) != 200 || utf8.RuneCountInString(got["communication"]) != 200 || !utf8.ValidString(got["counterparty"]) {
			t.Errorf("lengths = %d and %d runes, want 200 each", utf8.RuneCountInString(got["counterparty"]), utf8.RuneCountInString(got["communication"]))
		}
	})

	t.Run("on: a chat text is cut at 2000 characters", func(t *testing.T) {
		l := NewLog(10, true)
		text := strings.Repeat("é", 3000)
		l.Record(Entry{Question: text, Instructions: text, Reply: text, Lookups: []Lookup{{Tool: "days", Arguments: text}}})
		e := l.Snapshot(0, 0).Entries[0]
		if e.Instructions != text { // at most the prompt of the feature and what the application adds
			t.Errorf("instructions have %d characters", utf8.RuneCountInString(e.Instructions))
		}
		for name, got := range map[string]string{"question": e.Question, "reply": e.Reply, "arguments": e.Lookups[0].Arguments} {
			if utf8.RuneCountInString(got) != 2000 || !utf8.ValidString(got) {
				t.Errorf("%s has %d characters", name, utf8.RuneCountInString(got))
			}
		}
	})
}

func TestLogStatistics(t *testing.T) {
	l := NewLog(LogSize, false)
	for _, e := range []Entry{
		{Outcome: "answered", Millis: 100, TokensIn: ptr(70), TokensOut: ptr(6)},
		{Outcome: "answered", Millis: 300, TokensIn: ptr(80), TokensOut: ptr(4)},
		{Outcome: "none", Millis: 200}, // answered, but the provider reported no usage
		{Outcome: "rejected", Millis: 400, TokensIn: ptr(10), TokensOut: ptr(2)},
		{Outcome: "answered", Millis: 500, TokensIn: ptr(5)}, // half a usage figure counts as missing
		{Outcome: "daily_limit"},                             // never reached the provider
		{Outcome: "provider_error", Millis: 400},             // no answer, so no usage figure to miss
		{Outcome: "timeout", Millis: 1600},
	} {
		l.Record(e)
	}

	st := l.Snapshot(5, 300).Stats
	if st.CallsToday != 5 || st.DailyCap != 300 {
		t.Errorf("today = %d of %d, want 5 of 300", st.CallsToday, st.DailyCap)
	}
	if st.Calls != 7 { // the daily_limit entry is no call to the provider
		t.Errorf("Calls = %d, want 7", st.Calls)
	}
	if st.AvgMillis != 500 || st.MaxMillis != 1600 { // (100+300+200+400+500+400+1600) / 7
		t.Errorf("average %d ms, max %d ms; want 500 and 1600", st.AvgMillis, st.MaxMillis)
	}
	if st.TokensIn != 165 || st.TokensOut != 12 || st.NoUsage != 2 {
		t.Errorf("tokens %d in, %d out, %d without usage; want 165, 12, 2", st.TokensIn, st.TokensOut, st.NoUsage)
	}
	want := map[string]int{"answered": 3, "none": 1, "rejected": 1, "daily_limit": 1, "provider_error": 1, "timeout": 1}
	if len(st.Counts) != len(want) {
		t.Errorf("counts = %v, want %v", st.Counts, want)
	}
	for k, v := range want {
		if st.Counts[k] != v {
			t.Errorf("counts[%s] = %d, want %d", k, st.Counts[k], v)
		}
	}

	t.Run("an empty log has no division by zero and JSON arrays, not null", func(t *testing.T) {
		s := NewLog(LogSize, true).Snapshot(0, 300)
		if s.Stats.Calls != 0 || s.Stats.AvgMillis != 0 || s.Stats.MaxMillis != 0 {
			t.Errorf("stats = %+v", s.Stats)
		}
		raw, _ := json.Marshal(s)
		if !strings.Contains(string(raw), `"entries":[]`) || !strings.Contains(string(raw), `"counts":{}`) {
			t.Errorf("JSON = %s, want an empty array and an empty object", raw)
		}
	})

	t.Run("a snapshot is a copy", func(t *testing.T) {
		a := l.Snapshot(0, 0)
		a.Entries[0].Outcome, a.Stats.Counts["answered"] = "changed", 99
		b := l.Snapshot(0, 0)
		if b.Entries[0].Outcome != "timeout" || b.Stats.Counts["answered"] != 3 {
			t.Errorf("a change of the snapshot reached the log: %+v", b.Stats.Counts)
		}
	})
}

func TestLogCount(t *testing.T) {
	l := NewLog(LogSize, true)
	for i := 0; i < 2; i++ {
		l.Count("bad_request")
	}
	// Only bad_request is counted: a count must not pose as an outcome or add a figure of its
	// own, and a failed sign-in (auth_failed) belongs to no client's log (see Logs.CountAuthFailure).
	for i := 0; i < 3; i++ {
		l.Count("auth_failed")
	}
	l.Count("answered")
	l.Count("something else")

	s := l.Snapshot(0, 0)
	if len(s.Entries) != 0 {
		t.Errorf("a counted kind was listed: %+v", s.Entries)
	}
	if s.Stats.Counts["bad_request"] != 2 || len(s.Stats.Counts) != 1 {
		t.Errorf("counts = %v, want bad_request 2 only", s.Stats.Counts)
	}
	if s.Stats.Calls != 0 {
		t.Errorf("Calls = %d: a refused request is no call to the provider", s.Stats.Calls)
	}
}

func TestLogNilIsOff(t *testing.T) {
	var l *Log
	l.Record(Entry{Outcome: "answered"}) // no panic: a nil log is "no log"
	l.Count("auth_failed")
	if s := l.Snapshot(0, 300); len(s.Entries) != 0 || s.Stats.Counts == nil || s.Stats.DailyCap != 300 {
		t.Errorf("a nil log's snapshot = %+v, want an empty one", s)
	}
}

func TestLogs(t *testing.T) {
	ls := NewLogs(LogSize, []LogSpec{{Name: "bravo", ShowText: true}, {Name: "alpha"}})
	if got := ls.Names(); len(got) != 2 || got[0] != "bravo" || got[1] != "alpha" {
		t.Fatalf("Names = %v, want the order of the specs", got)
	}
	a, b := ls.For("alpha"), ls.For("bravo")
	if a == nil || b == nil || a == b || ls.For("alpha") != a {
		t.Fatalf("For: alpha %p, bravo %p", a, b)
	}
	fields := map[string]string{"counterparty": "Bravo-tegenpartij"}
	b.Record(Entry{Outcome: "answered", Fields: fields, AnswerID: "3", AnswerLabel: "Eten", Options: 2})
	a.Record(Entry{Outcome: "none", Fields: fields, AnswerID: "3", AnswerLabel: "Eten", Options: 2})
	sa, sb := a.Snapshot(0, 0), b.Snapshot(0, 0)
	if len(sa.Entries) != 1 || sa.Entries[0].Outcome != "none" || len(sb.Entries) != 1 || sb.Entries[0].Outcome != "answered" {
		t.Errorf("the rings are not separate: alpha %+v, bravo %+v", sa.Entries, sb.Entries)
	}
	// alpha keeps no text, bravo does.
	if e := sa.Entries[0]; sa.ShowText || e.Fields != nil || e.AnswerID != "" || e.AnswerLabel != "" || e.Options != 0 {
		t.Errorf("alpha kept text: %+v", e)
	}
	if e := sb.Entries[0]; !sb.ShowText || e.Fields["counterparty"] != "Bravo-tegenpartij" || e.AnswerLabel != "Eten" || e.Options != 2 {
		t.Errorf("bravo lost its text: %+v", e)
	}
	for _, name := range []string{"", "ALPHA", "charlie", "../alpha"} {
		if l := ls.For(name); l != nil {
			t.Errorf("For(%q) = %p, want nil", name, l)
		}
		ls.For(name).Record(Entry{Outcome: "answered"}) // nothing happens
	}
	var none *Logs
	if none.For("alpha") != nil || len(none.Names()) != 0 {
		t.Error("a nil *Logs has a log")
	}
	if got := NewLogs(LogSize, nil).Names(); len(got) != 0 {
		t.Errorf("Names of no specs = %v", got)
	}
}

// A failed sign-in is one gateway-wide number owned by Logs, outside every client's log.
func TestLogsAuthFailures(t *testing.T) {
	ls := NewLogs(LogSize, []LogSpec{{Name: "alpha", ShowText: true}, {Name: "bravo"}})
	ls.For("alpha").Record(Entry{Outcome: "answered", Fields: map[string]string{"counterparty": "x"}})
	snap := func() map[string][]byte {
		m := map[string][]byte{}
		for _, n := range ls.Names() {
			m[n], _ = json.Marshal(ls.For(n).Snapshot(1, 2))
		}
		return m
	}
	before := snap()
	if ls.AuthFailures() != 0 {
		t.Fatalf("AuthFailures = %d at the start", ls.AuthFailures())
	}

	const workers, each = 8, 500
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				ls.CountAuthFailure()
			}
		}()
	}
	wg.Wait()
	if got := ls.AuthFailures(); got != workers*each {
		t.Errorf("AuthFailures = %d, want %d", got, workers*each)
	}
	for name, raw := range snap() {
		if string(raw) != string(before[name]) {
			t.Errorf("%s's snapshot changed by failed sign-ins:\nbefore %s\nafter  %s", name, before[name], raw)
		}
	}

	var none *Logs
	none.CountAuthFailure() // no panic: a nil *Logs is "no log"
	if none.AuthFailures() != 0 {
		t.Errorf("a nil *Logs counts %d", none.AuthFailures())
	}
}

// Many goroutines write and read at once. Without a lock this loses counts (and
// the race detector, where it runs, flags it); with it every figure is exact.
func TestLogConcurrent(t *testing.T) {
	const writers, each = 8, 500
	l := NewLog(LogSize, true)
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				l.Record(Entry{Outcome: "answered", Millis: 2, TokensIn: ptr(3), TokensOut: ptr(1), Fields: map[string]string{"counterparty": "x"}})
				l.Count("bad_request")
				if n := len(l.Snapshot(0, 0).Entries); n > LogSize {
					t.Errorf("a snapshot holds %d entries", n)
					return
				}
			}
		}()
	}
	wg.Wait()

	total := writers * each
	s := l.Snapshot(0, 0)
	st := s.Stats
	if st.Calls != total || st.Counts["answered"] != total || st.Counts["bad_request"] != total {
		t.Errorf("calls %d, answered %d, bad_request %d; want %d each", st.Calls, st.Counts["answered"], st.Counts["bad_request"], total)
	}
	if st.TokensIn != 3*total || st.TokensOut != total || st.AvgMillis != 2 || st.MaxMillis != 2 || st.NoUsage != 0 {
		t.Errorf("stats = %+v", st)
	}
	if len(s.Entries) != LogSize {
		t.Errorf("entries = %d, want %d", len(s.Entries), LogSize)
	}
}
