package publishing

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/configtest"
)

const (
	longWait  = time.Minute
	shortWait = 50 * time.Millisecond
)

func siteFolder(t *testing.T) (folder, version string) {
	configtest.Under(t)
	os.MkdirAll(config.PublishDir, 0o755)
	folder = filepath.Join(t.TempDir(), "blog")
	os.Mkdir(folder, 0o755)
	version, err := FolderVersion(CurrentFolder, folder)
	if err != nil {
		t.Fatal(err)
	}
	return folder, version
}

func write(t *testing.T, status Status) {
	t.Helper()
	if err := Write("app", os.Getgid(), Record{Sites: map[string]Status{"blog": status}}); err != nil {
		t.Fatal(err)
	}
}

func TestAwaitWakesOnTheRecord(t *testing.T) {
	folder, version := siteFolder(t)
	write(t, Status{State: Live, Version: "an older deploy"})
	answered := make(chan Status)
	go func() { answered <- Await("app", folder, longWait) }()
	for _, state := range []State{Preparing, Loading} {
		write(t, Status{State: state, Version: version})
	}
	select {
	case status := <-answered:
		t.Fatalf("answered %+v before it was live", status)
	case <-time.After(shortWait):
	}
	write(t, Status{State: Live, Version: version})
	if status := <-answered; status.State != Live {
		t.Fatalf("%+v", status)
	}
}

func TestAwaitAnswers(t *testing.T) {
	folder, version := siteFolder(t)
	if status := Await("app", folder, shortWait); status.State != Waiting {
		t.Fatalf("nothing published yet: %+v", status)
	}
	write(t, Status{State: Live, Version: "an older deploy"})
	if status := Await("app", folder, shortWait); status.State != Waiting {
		t.Fatalf("an older deploy is live, not this one: %+v", status)
	}
	for _, state := range []State{Refused, Failed, LoadFailed} {
		write(t, Status{State: state, Version: version, Why: "why"})
		if status := Await("app", folder, longWait); status.State != state || status.Reason() != "why" {
			t.Fatalf("%s: %+v", state, status)
		}
	}
	os.RemoveAll(folder)
	if status := Await("app", folder, shortWait); status.State != Failed {
		t.Fatalf("the site was removed: %+v", status)
	}
}

func TestVersionTellsAReusedInodeApart(t *testing.T) {
	folder, version := siteFolder(t)
	first, _ := os.Stat(folder)
	os.Remove(folder)
	os.Mkdir(folder, 0o755)
	second, _ := os.Stat(folder)
	again, _ := FolderVersion(CurrentFolder, folder)
	if again == version {
		t.Fatalf("two folders, one version: %s", version)
	}
	if !os.SameFile(first, second) {
		t.Log("this filesystem gave the new folder another inode")
	}
	if inode, _, _ := strings.Cut(version, "-"); !SameVersion(inode, version) || SameVersion("1"+inode, version) || SameVersion(version, again) {
		t.Fatal("an inode recorded by an older nook should still count, and nothing else")
	}
}
