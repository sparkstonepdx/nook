package core

// Apps on hold: stopped by a move of the server or of the app itself, or paused while a backup or a restore works on
// their files. Nothing publishes an app that's on hold or takes its store update further. Each kind of hold ends with
// an event that has both look at the app again.

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"syscall"

	"github.com/sparkstonepdx/nook/internal/config"
)

func onHold(app string) bool {
	return isUnwatched(app) || isPaused(app) || heldByMove(app) != nil || AppsHeld() != nil
}

// betweenSteps begins or ends a hold while nothing works on the apps' files: a sync or a step of a store update that's
// going finishes first, and the next one sees the hold.
func betweenSteps(work func() error) error {
	finish, err := lockUpdateSteps(syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer finish()
	unlock, err := Lock()
	if err != nil {
		return err
	}
	defer unlock()
	return work()
}

// beginUpdateStep keeps holds from beginning until the step is finished. Steps of different apps don't wait for each
// other. Nothing may begin a hold inside one.
func beginUpdateStep() (finish func(), err error) { return lockUpdateSteps(syscall.LOCK_SH) }

func lockUpdateSteps(how int) (unlock func(), err error) {
	os.MkdirAll(config.StateDir, 0o700)
	file, err := os.OpenFile(filepath.Join(config.StateDir, "update-steps.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), how); err != nil {
		file.Close()
		return nil, err
	}
	return func() { file.Close() }, nil
}

const holdMarkBytes = 8

// noteHold leaves a mark that's different every time, so a health check can tell that an app woke or was stopped while
// it was asking. An app that's still paused has a mark of its own.
func noteHold() {
	mark := make([]byte, holdMarkBytes)
	rand.Read(mark)
	os.MkdirAll(filepath.Dir(config.LastHold), 0o755)
	config.WriteAtomic(config.LastHold, []byte(hex.EncodeToString(mark)), 0o644)
}

func lastHold() string {
	mark, _ := os.ReadFile(config.LastHold)
	return string(mark)
}
