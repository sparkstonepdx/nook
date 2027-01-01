package publishing

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A deploy is told by this where the filesystem has no inode generations, so it has to be the folder's own and has to
// stay as it is while the files in it change.
func TestBirthTime(t *testing.T) {
	folder := t.TempDir()
	stat, err := exec.Command("stat", "-c", "%.9W", folder).Output()
	want := strings.TrimSpace(string(stat))
	if err != nil || strings.HasPrefix(want, "0") {
		t.Skip("this filesystem doesn't keep when a folder was made")
	}
	open, err := os.Open(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()
	if got := birthTime(int(open.Fd())); got != want {
		t.Fatalf("%q, and stat says %q", got, want)
	}
	os.WriteFile(filepath.Join(folder, "index.html"), nil, 0o644)
	os.Chtimes(folder, time.Unix(1, 0), time.Unix(1, 0))
	if got := birthTime(int(open.Fd())); got != want {
		t.Errorf("%q after its files changed, and %q before", got, want)
	}
}
