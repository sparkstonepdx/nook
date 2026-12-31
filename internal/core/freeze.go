package core

// Pausing an app while its files are read (systemctl freeze on its slice). A paused app answers nobody, so it must
// never stay paused, whatever stops the work part way: a crash, a kill, an update of nook.
//
// Whoever pauses apps holds the freeze lock for as long as it works. The kernel lets go of it when that process ends,
// however it ends. A small unit of its own (the thaw guard) waits for that moment and wakes every app.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/sparkstonepdx/nook/internal/config"
)

var errBackupsBusy = errors.New("a backup or a restore is already running: try again when it's done")

// lockBackups is the lock every backup and restore holds. Close it to let go.
func lockBackups() (*os.File, error) {
	os.MkdirAll(backupDir, 0o700)
	lock, err := os.OpenFile(lockPath(), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		lock.Close()
		return nil, errBackupsBusy
	}
	return lock, nil
}

func freezeLockPath() string { return filepath.Join(backupDir, "freeze.lock") }

func waitForFreezeLock() (*os.File, error) {
	os.MkdirAll(backupDir, 0o700)
	lock, err := os.OpenFile(freezeLockPath(), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

// startThawGuard starts the unit that waits for this process to finish. It's outside this process's own unit, so
// stopping that one doesn't stop the guard.
var startThawGuard = func() error {
	if out, err := Run("systemd-run", "--quiet", "--collect", config.HostBin, "backup", "thaw"); err != nil {
		return fmt.Errorf("%v %s", err, strings.TrimSpace(out))
	}
	return nil
}

// beginFreezing is called with the backup lock held, before any app is paused. It wakes what an earlier run left
// paused, and starts the guard. Close what it returns when no app is paused any more.
func (h *Host) beginFreezing() (*os.File, error) {
	lock, err := waitForFreezeLock()
	if err != nil {
		return nil, err
	}
	thawApps()
	if err := startThawGuard(); err != nil {
		h.say("couldn't start the guard that wakes apps if this stops part way: %v", err)
	}
	return lock, nil
}

// ThawWhenFreezingEnds is the guard: it waits until nobody is pausing apps, then wakes them all.
func ThawWhenFreezingEnds() error {
	lock, err := waitForFreezeLock()
	if err != nil {
		return err
	}
	defer lock.Close()
	thawApps()
	return nil
}

// recoverFrozen runs as the helper starts: an older nook had no guard, so the update from it can leave an app paused.
func recoverFrozen() {
	if !backupLocked() {
		ThawWhenFreezingEnds()
	}
}

func pausedPath(app string) string { return filepath.Join(config.PausedDir, app) }

func isPaused(app string) bool { return fileExists(pausedPath(app)) }

func anyPaused() bool {
	marks, _ := os.ReadDir(config.PausedDir)
	return len(marks) > 0
}

// freezeApp pauses app between two steps. No sync touches it until thawApp: a service that's restarted while it's
// paused can't stop properly, and is killed.
func freezeApp(app string) bool {
	err := betweenSteps(func() error {
		os.MkdirAll(config.PausedDir, 0o755)
		return os.WriteFile(pausedPath(app), nil, 0o644)
	})
	if err != nil {
		return false
	}
	if systemctl("freeze", sliceUnit(app)) != nil {
		thawApp(app)
		return false
	}
	return true
}

// thawApp wakes app. The helper sees the mark go, and publishes what arrived while app was paused.
func thawApp(app string) {
	systemctl("thaw", sliceUnit(app))
	if isPaused(app) {
		noteHold()
		betweenSteps(func() error { return os.Remove(pausedPath(app)) })
	}
}

func thawApps() {
	apps := Apps()
	marks, _ := os.ReadDir(config.PausedDir)
	for _, mark := range marks {
		if !slices.Contains(apps, mark.Name()) { // deleted since
			apps = append(apps, mark.Name())
		}
	}
	for _, app := range apps {
		thawApp(app)
	}
}
