package gateway

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ErrDailyLimit means today's cap of provider calls is used up.
var ErrDailyLimit = errors.New("daily limit reached")

// Limiter counts provider calls per day and keeps the count in a small file,
// so a restart does not hand out a fresh cap.
type Limiter struct {
	mu    sync.Mutex
	path  string
	max   int
	now   func() time.Time
	state limitState
}

type limitState struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
}

// NewLimiter loads the count from path. A missing, unreadable or corrupt file
// starts at zero: the file only holds a counter, so a fresh day's budget is the
// safe default over refusing to start.
func NewLimiter(path string, max int, now func() time.Time) *Limiter {
	l := &Limiter{path: path, max: max, now: now}
	if raw, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(raw, &l.state) != nil {
			l.state = limitState{}
		}
	}
	return l
}

// Take uses one call of today's cap, or returns ErrDailyLimit. The new count is
// on disk before it returns; if saving fails the call is not counted and the
// error is returned, so the cap is never exceeded by a restart.
func (l *Limiter) Take() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	next := limitState{Date: l.now().Format("2006-01-02"), Count: l.state.Count}
	if next.Date != l.state.Date {
		next.Count = 0
	}
	if next.Count >= l.max {
		return ErrDailyLimit
	}
	next.Count++
	if err := l.save(next); err != nil {
		return err
	}
	l.state = next
	return nil
}

// Today reads the calls used today and the cap, for the statistics page. It
// counts nothing: Take stays the only way to use a call.
func (l *Limiter) Today() (used, max int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state.Date != l.now().Format("2006-01-02") {
		return 0, l.max
	}
	return l.state.Count, l.max
}

// save writes through a temp file and a rename so a crash leaves the old count
// or the new one, never half a file. CreateTemp makes the file 0600.
func (l *Limiter) save(s limitState) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(l.path), "limit-*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(raw)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), l.path)
	}
	if werr != nil {
		os.Remove(tmp.Name())
	}
	return werr
}
