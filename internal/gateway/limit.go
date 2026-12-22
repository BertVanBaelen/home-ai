package gateway

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ErrDailyLimit means a client's cap of provider calls for today is used up.
var ErrDailyLimit = errors.New("daily limit reached")

// Limiter counts provider calls per client and per local day, and keeps the
// counts in a small file, so a restart does not hand out a fresh cap. A client
// is its name: renaming it starts a fresh count.
type Limiter struct {
	mu    sync.Mutex
	path  string
	now   func() time.Time
	state limitState
}

type limitState struct {
	Date   string         `json:"date"`
	Counts map[string]int `json:"counts"`
}

// NewLimiter loads the counts from path. A missing, unreadable or corrupt file
// starts at zero: the file only holds counters, so a fresh day's budget is the
// safe default over refusing to start.
func NewLimiter(path string, now func() time.Time) *Limiter {
	l := &Limiter{path: path, now: now}
	if raw, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(raw, &l.state) != nil {
			l.state = limitState{}
		}
	}
	return l
}

// Take uses one of client's max calls of today, or returns ErrDailyLimit. The
// new count is on disk before it returns; if saving fails the call is not
// counted and the error is returned, so the cap is never exceeded by a restart.
func (l *Limiter) Take(client string, max int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	next := limitState{Date: l.now().Format("2006-01-02"), Counts: map[string]int{}}
	if next.Date == l.state.Date {
		for k, v := range l.state.Counts {
			next.Counts[k] = v
		}
	}
	if next.Counts[client] >= max {
		return ErrDailyLimit
	}
	next.Counts[client]++
	if err := l.save(next); err != nil {
		return err
	}
	l.state = next
	return nil
}

// Today reads client's calls used today and passes its cap through, for the
// status and the statistics page. It counts nothing: Take stays the only way
// to use a call.
func (l *Limiter) Today(client string, max int) (used, cap int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state.Date != l.now().Format("2006-01-02") {
		return 0, max
	}
	return l.state.Counts[client], max
}

// save writes through a temp file, a sync and a rename so a crash or a power cut
// leaves the old count or the new one, never half a file or an empty one.
// CreateTemp makes the file 0600.
func (l *Limiter) save(s limitState) error {
	return writePrivate(l.path, "limit-*.tmp", s)
}

func writePrivate(path, pattern string, s any) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return err
	}
	_, werr := tmp.Write(raw)
	if werr == nil {
		werr = tmp.Sync() // without it a power cut can leave an empty file after the rename: read as zero, a fresh budget
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		os.Remove(tmp.Name())
	}
	return werr
}
