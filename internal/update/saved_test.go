package update

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
)

// A server's folders under a temporary one, saved with the real rules.
func TestSavedData(t *testing.T) {
	needsRsync(t)
	newFakeServer(t)
	root := t.TempDir()
	for _, path := range []*string{&config.WebStateDir, &config.SSHKeysDir, &config.CaddyDir, &config.LibDir, &config.WWWDir, &config.RuntimeDir, &config.UnitsDir} {
		old := *path
		*path = filepath.Join(root, old)
		t.Cleanup(func() { *path = old })
	}
	savedDir = config.LibDir + "/before-update"
	savedFolders = nookFolders
	oldEtc := etcNook
	etcNook = filepath.Join(root, etcNook)
	t.Cleanup(func() { etcNook = oldEtc })

	write := func(path, text string) {
		t.Helper()
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.Remove(path) // like config.WriteAtomic: never into the file that's there
		if err := os.WriteFile(path, []byte(text), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	old := map[string]string{
		etcNook + "/store.json":                               "old store",
		etcNook + "/env/blog.env":                             "old env",
		config.LibDir + "/apps/blog.json":                     "old app",
		config.WWWDir + "/blog/site/index.html":               "old page",
		config.WebStateDir + "/users.json":                    "old users",
		config.CaddyDir + "/nook/blog.caddy":                  "old route",
		config.UnitsDir + "/nook-blog--site.service":          "old unit",
		config.UnitsDir + "/nook-same.service":                "same",
		config.UnitsDir + "/caddy.service.d/nook.conf":        "old drop-in",
		config.UnitsDir + "/multi-user.target.wants/nook-old": "",
	}
	for path, text := range old {
		write(path, text)
	}
	kept := map[string]string{ // not part of the copy, so what they are now stays
		config.LibDir + "/update-job.json":        "this update",
		config.UnitsDir + "/someone-else.service": "theirs",
		config.UnitsDir + "/" + finisherUnit:      "the finisher",
		etcNook + "/state/store.lock":             "",
	}
	for path := range kept {
		write(path, "before")
	}
	if err := saveData(); err != nil {
		t.Fatal(err)
	}
	lockBefore, _ := os.Stat(etcNook + "/state/store.lock")

	for path := range old {
		if !strings.Contains(path, "same") {
			write(path, "NEW"+filepath.Base(path))
		}
	}
	os.Remove(etcNook + "/env/blog.env")
	added := []string{etcNook + "/new.json", config.WWWDir + "/blog/site/new.html", config.UnitsDir + "/nook-new.service"}
	for _, path := range added {
		write(path, "new")
	}
	for path, text := range kept {
		if !strings.HasSuffix(path, ".lock") {
			write(path, text)
		}
	}
	if err := saveData(); err != nil { // cut off and started again: the copy stays the old data
		t.Fatal(err)
	}

	var verbs []string
	unitVerb = func(verb, unit string) error { verbs = append(verbs, verb+" "+unit); return nil }
	if err := restoreData(); err != nil {
		t.Fatal(err)
	}
	for path, want := range old {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s is %q (%v)", path, got, err)
		}
	}
	for _, path := range added {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s is still there", path)
		}
	}
	for path, want := range kept {
		if got, _ := os.ReadFile(path); !strings.HasSuffix(path, ".lock") && string(got) != want {
			t.Errorf("%s was put back to %q", path, got)
		}
	}
	if lockAfter, err := os.Stat(etcNook + "/state/store.lock"); err != nil || !os.SameFile(lockBefore, lockAfter) {
		t.Error("an open lock was replaced")
	}
	slices.Sort(verbs)
	if want := []string{"stop nook-new.service", "try-restart nook-blog--site.service"}; !slices.Equal(verbs, want) {
		t.Errorf("services: %q", verbs)
	}
}

func TestNoRoomForTheCopy(t *testing.T) {
	server := newFakeServer(t)
	savedDir = filepath.Join(server.dir, "not-a-folder", "saved")
	os.WriteFile(filepath.Join(server.dir, "not-a-folder"), nil, 0o600)
	err := Apply(io.Discard, false, nil)
	if err == nil || !strings.Contains(err.Error(), "couldn't save a copy") || installed(t) != "v1.0.0" || server.config() != "old" {
		t.Fatalf("said %v, runs %s with %q", err, installed(t), server.config())
	}
}

// The server starts with one program replaced and the other not.
func TestCutOffBetweenThePrograms(t *testing.T) {
	server := newFakeServer(t)
	running, err := startJob("v1.0.0", "v1.1.0", false)
	if err != nil {
		t.Fatal(err)
	}
	running.begin(StepInstall)
	if err := keepOldVersion("v1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := replace(config.AppBin, []byte("new nook"), 0o755); err != nil {
		t.Fatal(err)
	}
	running.unlock()
	if err := Finish(io.Discard); err != nil {
		t.Fatal(err)
	}
	page, _ := os.ReadFile(config.AppBin)
	if job := CurrentJob(); !job.Done || job.Error != stoppedPartway || string(page) != "old nook" || installed(t) != "v1.0.0" || len(server.leftovers()) != 0 || len(server.ran) != 0 {
		t.Fatalf("%+v, runs %s and %q, left %q, ran %q", job, installed(t), page, server.leftovers(), server.ran)
	}
}

func TestFinisherCannotStart(t *testing.T) {
	server := newFakeServer(t)
	startFinisher = func() error { return errors.New("no systemd") }
	if err := Apply(io.Discard, false, nil); err == nil || installed(t) != "v1.0.0" || len(server.leftovers()) != 0 || server.retired != 1 {
		t.Fatalf("said %v, runs %s, left %q", err, installed(t), server.leftovers())
	}
}

func TestSettled(t *testing.T) {
	newFakeServer(t)
	Settled() // nothing's being tried
	running, err := startJob("v1.0.0", "v1.1.0", false)
	if err != nil {
		t.Fatal(err)
	}
	if Trying() {
		t.Fatal("downloading is no reason to wait")
	}
	release, err := holdApps()
	if err != nil {
		t.Fatal(err)
	}
	running.begin(StepRestart)
	settled := make(chan bool)
	go func() { Settled(); close(settled) }()
	select {
	case <-settled:
		t.Fatal("didn't wait")
	case <-time.After(30 * time.Millisecond):
	}
	running.finish(errors.New("it went back"))
	release()
	<-settled
}
