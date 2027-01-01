package publishing

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileHandle(t *testing.T) {
	folder, _ := siteFolder(t)
	handle := func() string {
		open, err := os.Open(folder)
		if err != nil {
			t.Fatal(err)
		}
		defer open.Close()
		return fileHandle(int(open.Fd()))
	}
	first := handle()
	if first == "" {
		t.Skip("this kernel or filesystem has no handles")
	}
	os.WriteFile(filepath.Join(folder, "index.html"), nil, 0o644)
	os.Chtimes(folder, time.Unix(1, 0), time.Unix(1, 0))
	if got := handle(); got != first {
		t.Errorf("%q after its files changed, and %q before", got, first)
	}
	os.RemoveAll(folder)
	os.Mkdir(folder, 0o755)
	if handle() == first {
		t.Error("another folder in its place has the same handle")
	}
}
