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

func appSlice(app string) string { return "nook-" + app + ".slice" }

func freezeApp(app string) bool { return systemctl("freeze", appSlice(app)) == nil }

func thawApp(app string) { systemctl("thaw", appSlice(app)) }

func thawApps() {
	for _, app := range listApps() {
		thawApp(app)
	}
}
