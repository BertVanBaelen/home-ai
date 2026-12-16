package gateway

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestLimiter(t *testing.T) {
	day := time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC)
	now := func() time.Time { return day }
	path := filepath.Join(t.TempDir(), "limit.json")

	l := NewLimiter(path, now)
	for i := 0; i < 2; i++ {
		if err := l.Take("a", 2); err != nil {
			t.Fatalf("take %d: %v", i+1, err)
		}
	}
	if err := l.Take("a", 2); !errors.Is(err, ErrDailyLimit) {
		t.Fatalf("third take: got %v, want ErrDailyLimit", err)
	}
	// a at its cap leaves b untouched.
	if err := l.Take("b", 2); err != nil {
		t.Fatalf("b after a is at its cap: %v", err)
	}

	t.Run("file holds the date and a count per client", func(t *testing.T) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Date   string         `json:"date"`
			Counts map[string]int `json:"counts"`
		}
		var keys map[string]any
		if json.Unmarshal(raw, &got) != nil || json.Unmarshal(raw, &keys) != nil || len(keys) != 2 ||
			got.Date != "2026-12-15" || len(got.Counts) != 2 || got.Counts["a"] != 2 || got.Counts["b"] != 1 {
			t.Fatalf("file = %s", raw)
		}
		if runtime.GOOS != "windows" { // Windows has no unix file modes
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o600 {
				t.Fatalf("mode = %v, want 0600", fi.Mode().Perm())
			}
		}
	})

	t.Run("restart keeps the counts", func(t *testing.T) {
		l := NewLimiter(path, now)
		if err := l.Take("a", 2); !errors.Is(err, ErrDailyLimit) {
			t.Fatalf("a after restart: got %v, want ErrDailyLimit", err)
		}
		if used, _ := l.Today("b", 2); used != 1 {
			t.Fatalf("b after restart: used %d, want 1", used)
		}
	})

	t.Run("a raised cap gives room at once", func(t *testing.T) {
		if err := NewLimiter(path, now).Take("a", 3); err != nil {
			t.Fatalf("a with cap 3: %v", err)
		}
	})

	t.Run("next day resets every client", func(t *testing.T) {
		tomorrow := func() time.Time { return day.Add(24 * time.Hour) }
		l := NewLimiter(path, tomorrow)
		if used, _ := l.Today("b", 2); used != 0 {
			t.Fatalf("b on the new day: used %d", used)
		}
		for i := 0; i < 2; i++ {
			if err := l.Take("a", 2); err != nil {
				t.Fatalf("take %d on the new day: %v", i+1, err)
			}
		}
		if err := l.Take("a", 2); !errors.Is(err, ErrDailyLimit) {
			t.Fatalf("third take on the new day: got %v, want ErrDailyLimit", err)
		}
		if used, _ := l.Today("b", 2); used != 0 {
			t.Fatalf("b on the new day after a's takes: used %d", used)
		}
	})

	t.Run("corrupt file starts at zero", func(t *testing.T) {
		for _, content := range []string{"{not json", `{"date":"2026-12-15","count":7}`, `{"date":"2026-12-15","counts":[1]}`} {
			bad := filepath.Join(t.TempDir(), "limit.json")
			if err := os.WriteFile(bad, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			l := NewLimiter(bad, now)
			if err := l.Take("a", 1); err != nil {
				t.Fatalf("%s: take: %v", content, err)
			}
			if err := l.Take("a", 1); !errors.Is(err, ErrDailyLimit) {
				t.Fatalf("%s: second take: got %v, want ErrDailyLimit", content, err)
			}
		}
	})

	t.Run("unreadable file starts at zero", func(t *testing.T) {
		dir := t.TempDir() // a directory in place of the file cannot be read as one
		bad := filepath.Join(dir, "limit.json")
		if err := os.Mkdir(bad, 0o700); err != nil {
			t.Fatal(err)
		}
		// The count starts at zero; saving then fails, and that is an error, not a free call.
		if err := NewLimiter(bad, now).Take("a", 1); err == nil || errors.Is(err, ErrDailyLimit) {
			t.Fatalf("take with an unwritable path: got %v, want a write error", err)
		}
	})

	t.Run("failed save does not use up a call", func(t *testing.T) {
		dir := t.TempDir()
		l := NewLimiter(filepath.Join(dir, "gone", "limit.json"), now)
		if err := l.Take("a", 1); err == nil {
			t.Fatal("take with a missing directory: want an error")
		}
		if used, _ := l.Today("a", 1); used != 0 {
			t.Fatalf("a failed save was counted: %d", used)
		}
		if err := os.Mkdir(filepath.Join(dir, "gone"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := l.Take("a", 1); err != nil {
			t.Fatalf("take after the directory exists: %v", err)
		}
	})
}

func TestLimiterToday(t *testing.T) {
	day := time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC)
	clock := day
	path := filepath.Join(t.TempDir(), "limit.json")
	l := NewLimiter(path, func() time.Time { return clock })

	if n, max := l.Today("a", 3); n != 0 || max != 3 {
		t.Fatalf("fresh limiter: Today = %d of %d, want 0 of 3", n, max)
	}
	for i := 1; i <= 3; i++ {
		if err := l.Take("a", 3); err != nil {
			t.Fatal(err)
		}
		if n, max := l.Today("a", 3); n != i || max != 3 {
			t.Fatalf("after %d takes: Today = %d of %d", i, n, max)
		}
	}
	// Reading never counts: a refused Take and many reads leave the figure alone.
	for i := 0; i < 5; i++ {
		l.Today("a", 3)
	}
	if err := l.Take("a", 3); !errors.Is(err, ErrDailyLimit) {
		t.Fatalf("take over the cap: %v", err)
	}
	if n, _ := l.Today("a", 3); n != 3 {
		t.Errorf("Today = %d after a refused take, want 3", n)
	}
	if n, max := l.Today("b", 9); n != 0 || max != 9 {
		t.Errorf("another client: Today = %d of %d, want 0 of 9", n, max)
	}

	t.Run("a new day reads zero before the first take", func(t *testing.T) {
		clock = day.Add(24 * time.Hour)
		if n, max := l.Today("a", 3); n != 0 || max != 3 {
			t.Errorf("next day: Today = %d of %d, want 0 of 3", n, max)
		}
	})

	t.Run("the count survives a restart", func(t *testing.T) {
		clock = day
		if n, _ := NewLimiter(path, func() time.Time { return clock }).Today("a", 3); n != 3 {
			t.Errorf("after restart: Today = %d, want 3", n)
		}
	})
}
