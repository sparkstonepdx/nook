package inotify

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestChangesWaitForTheReader(t *testing.T) {
	folder := t.TempDir()
	w, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	watch, err := w.AddFolder(folder, syscall.IN_CREATE)
	if err != nil {
		t.Fatal(err)
	}
	const files = 200
	for i := range files { // nobody is reading yet
		os.WriteFile(filepath.Join(folder, fmt.Sprintf("file-%d", i)), nil, 0o600)
	}
	w.SetDeadline(time.Now().Add(time.Minute))
	for i := range files {
		event, err := w.Next()
		if err != nil || event.Watch != watch || event.Name != fmt.Sprintf("file-%d", i) {
			t.Fatalf("%d: %+v %v", i, event, err)
		}
	}
	w.SetDeadline(time.Now())
	if _, err := w.Next(); !os.IsTimeout(err) {
		t.Fatalf("no more changes: %v", err)
	}
}

func TestNeverThroughALink(t *testing.T) {
	folder := t.TempDir()
	link := filepath.Join(folder, "link")
	os.Symlink(t.TempDir(), link)
	w, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.AddFolder(link, syscall.IN_CREATE); err == nil {
		t.Fatal("followed a link")
	}
}
