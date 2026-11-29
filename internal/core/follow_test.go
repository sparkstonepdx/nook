package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFollowFile(t *testing.T) {
	old := followEvery
	followEvery = 10 * time.Millisecond
	t.Cleanup(func() { followEvery = old })
	p := filepath.Join(t.TempDir(), "site.log")
	os.WriteFile(p, []byte("before\n"), 0o644)
	var mu sync.Mutex
	var got strings.Builder
	stop := errors.New("stop")
	done := make(chan struct{})
	quit := false
	go func() {
		followFile(p, func(v any) error {
			mu.Lock()
			defer mu.Unlock()
			if m, ok := v.(map[string]string); ok {
				got.WriteString(m["append"])
			}
			if quit {
				return stop
			}
			return nil
		})
		close(done)
	}()
	wait := func(want string) {
		t.Helper()
		for i := 0; i < 200; i++ {
			mu.Lock()
			ok := strings.HasSuffix(got.String(), want)
			mu.Unlock()
			if ok {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("never got %q, have %q", want, got.String())
	}
	time.Sleep(30 * time.Millisecond)
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("one\n")
	f.Close()
	wait("one\n")
	// rotated: a new file in its place is read from its start
	os.Rename(p, p+".1")
	os.WriteFile(p, []byte("two\n"), 0o644)
	wait("two\n")
	// truncated, then written
	os.WriteFile(p, []byte("3\n"), 0o644)
	wait("3\n")
	if strings.Contains(got.String(), "before") {
		t.Fatal("sent what was there before following started")
	}
	mu.Lock()
	quit = true
	mu.Unlock()
	f, _ = os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("bye\n")
	f.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("didn't stop when send failed")
	}
}
