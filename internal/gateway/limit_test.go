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

	l := NewLimiter(path, 2, now)
	for i := 0; i < 2; i++ {
		if err := l.Take(); err != nil {
			t.Fatalf("take %d: %v", i+1, err)
		}
	}
	if err := l.Take(); !errors.Is(err, ErrDailyLimit) {
		t.Fatalf("third take: got %v, want ErrDailyLimit", err)
	}

	t.Run("file holds only date and count", func(t *testing.T) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got["date"] != "2026-12-15" || got["count"] != float64(2) {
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

	t.Run("restart keeps the count", func(t *testing.T) {
		if err := NewLimiter(path, 2, now).Take(); !errors.Is(err, ErrDailyLimit) {
			t.Fatalf("after restart: got %v, want ErrDailyLimit", err)
		}
	})

	t.Run("next day resets", func(t *testing.T) {
		tomorrow := func() time.Time { return day.Add(24 * time.Hour) }
		l := NewLimiter(path, 2, tomorrow)
		for i := 0; i < 2; i++ {
			if err := l.Take(); err != nil {
				t.Fatalf("take %d on the new day: %v", i+1, err)
			}
		}
		if err := l.Take(); !errors.Is(err, ErrDailyLimit) {
			t.Fatalf("third take on the new day: got %v, want ErrDailyLimit", err)
		}
	})

	t.Run("corrupt file starts at zero", func(t *testing.T) {
		bad := filepath.Join(t.TempDir(), "limit.json")
		if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		l := NewLimiter(bad, 1, now)
		if err := l.Take(); err != nil {
			t.Fatalf("take on a corrupt file: %v", err)
		}
		if err := l.Take(); !errors.Is(err, ErrDailyLimit) {
			t.Fatalf("second take: got %v, want ErrDailyLimit", err)
		}
	})

	t.Run("unreadable file starts at zero", func(t *testing.T) {
		dir := t.TempDir() // a directory in place of the file cannot be read as one
		bad := filepath.Join(dir, "limit.json")
		if err := os.Mkdir(bad, 0o700); err != nil {
			t.Fatal(err)
		}
		// The count starts at zero; saving then fails, and that is an error, not a free call.
		if err := NewLimiter(bad, 1, now).Take(); err == nil || errors.Is(err, ErrDailyLimit) {
			t.Fatalf("take with an unwritable path: got %v, want a write error", err)
		}
	})

	t.Run("failed save does not use up a call", func(t *testing.T) {
		dir := t.TempDir()
		l := NewLimiter(filepath.Join(dir, "gone", "limit.json"), 1, now)
		if err := l.Take(); err == nil {
			t.Fatal("take with a missing directory: want an error")
		}
		if err := os.Mkdir(filepath.Join(dir, "gone"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := l.Take(); err != nil {
			t.Fatalf("take after the directory exists: %v", err)
		}
	})
}

func TestLimiterToday(t *testing.T) {
	day := time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC)
	clock := day
	path := filepath.Join(t.TempDir(), "limit.json")
	l := NewLimiter(path, 3, func() time.Time { return clock })

	if n, max := l.Today(); n != 0 || max != 3 {
		t.Fatalf("fresh limiter: Today = %d of %d, want 0 of 3", n, max)
	}
	for i := 1; i <= 3; i++ {
		if err := l.Take(); err != nil {
			t.Fatal(err)
		}
		if n, max := l.Today(); n != i || max != 3 {
			t.Fatalf("after %d takes: Today = %d of %d", i, n, max)
		}
	}
	// Reading never counts: a refused Take and many reads leave the figure alone.
	for i := 0; i < 5; i++ {
		l.Today()
	}
	if err := l.Take(); !errors.Is(err, ErrDailyLimit) {
		t.Fatalf("take over the cap: %v", err)
	}
	if n, _ := l.Today(); n != 3 {
		t.Errorf("Today = %d after a refused take, want 3", n)
	}

	t.Run("a new day reads zero before the first take", func(t *testing.T) {
		clock = day.Add(24 * time.Hour)
		if n, max := l.Today(); n != 0 || max != 3 {
			t.Errorf("next day: Today = %d of %d, want 0 of 3", n, max)
		}
	})

	t.Run("the count survives a restart", func(t *testing.T) {
		clock = day
		if n, _ := NewLimiter(path, 3, func() time.Time { return clock }).Today(); n != 3 {
			t.Errorf("after restart: Today = %d, want 3", n)
		}
	})
}
