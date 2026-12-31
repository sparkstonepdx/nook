package core

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/config"
)

const testProcess = "NOOK_TEST_PROCESS"

// TestFreezeProcess isn't a test of its own: it's the process that backs up, or the guard, in the test below.
func TestFreezeProcess(t *testing.T) {
	role := os.Getenv(testProcess)
	if role == "" {
		t.Skip("runs as part of TestAppWakesWhenItsBackupIsKilled")
	}
	backupDir = os.Getenv("NOOK_TEST_BACKUP_DIR")
	config.AppsDir, config.PausedDir, lockFile = os.Getenv("NOOK_TEST_APPS_DIR"), os.Getenv("NOOK_TEST_PAUSED_DIR"), os.Getenv("NOOK_TEST_LOCK_FILE")
	appAccount = func(string) (int, int, error) { return os.Getuid(), os.Getgid(), nil }
	if role == "guard" {
		if err := ThawWhenFreezingEnds(); err != nil {
			t.Fatal(err)
		}
		return
	}
	freezing, err := New(os.Stderr).beginFreezing()
	if err != nil {
		t.Fatal(err)
	}
	defer freezing.Close()
	freezeApp("blog")
	select {} // killed here
}

// G6: whatever stops a backup part way, no app stays paused.
func TestAppWakesWhenItsBackupIsKilled(t *testing.T) {
	s := newOneAppServer(t)
	paused := filepath.Join(s.dir, "paused")
	s.script("systemctl", `case "$1" in freeze) touch `+paused+`;; thaw) rm -f `+paused+`;; esac`)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.script("systemd-run", testProcess+"=guard setsid "+self+" -test.run '^TestFreezeProcess$' >/dev/null 2>&1 &")

	backup := exec.Command(self, "-test.run", "^TestFreezeProcess$")
	backup.Env = append(os.Environ(), testProcess+"=backup", "NOOK_TEST_BACKUP_DIR="+backupDir,
		"NOOK_TEST_APPS_DIR="+config.AppsDir, "NOOK_TEST_PAUSED_DIR="+config.PausedDir, "NOOK_TEST_LOCK_FILE="+lockFile)
	if err := backup.Start(); err != nil {
		t.Fatal(err)
	}
	s.waitUntil("the app is paused", func() bool { return fileExists(paused) })
	backup.Process.Kill()
	backup.Wait()
	s.waitUntil("the app is awake", func() bool { return !fileExists(paused) && !isPaused("blog") })
}

// G6: an app paused by a backup that an update of nook stopped wakes as the new helper starts.
func TestHelperWakesAppsAsItStarts(t *testing.T) {
	s := newOneAppServer(t)
	recoverFrozen()
	if !strings.Contains(s.read(s.systemdLog), "thaw nook-blog.slice") {
		t.Error("the app stays paused")
	}

	s = newOneAppServer(t)
	lock, err := lockBackups() // a backup in another process is still reading
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	recoverFrozen()
	if strings.Contains(s.read(s.systemdLog), "thaw") {
		t.Error("woke an app while a backup reads it")
	}
}

// S7: a restore paused and woke the app a running backup was reading.
func TestRestoreWaitsItsTurn(t *testing.T) {
	s := newOneAppServer(t)
	started, letGo := s.holdBackup()
	done := make(chan error, 1)
	go func() { done <- New(&strings.Builder{}).BackupRun("by hand") }()
	started()
	if err := New(&strings.Builder{}).BackupRestoreApp("blog", "latest"); !errors.Is(err, errBackupsBusy) {
		t.Errorf("restored during a backup: %v", err)
	}
	if strings.Contains(s.read(s.resticLog), "restore ") {
		t.Error("restic restored during a backup")
	}
	letGo()
	if err := <-done; err != nil {
		t.Error(err)
	}
}
