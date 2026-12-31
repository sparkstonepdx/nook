package core

// Whether this server's apps may run here, while a whole server moves (pair.go).
//
// One value says so: the state in move.json. No file means this server runs its apps as usual. While there is a file
// the apps stay stopped, whatever asks for them: every app unit has a systemd condition on that file (ensureMoveGate),
// and nothing in sites/ is published (publish, siteWatcher). What arrives in the meantime is published when the apps
// start here again. Backups are refused too, since both servers back up
// under the same name and the daily clean-up keeps only the newest backup of each day.
//
// moveBy is the only function that changes it, and nextMoveState is the table. The file never goes in a backup and is
// never restored from one: it's about this server, not about its apps.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/sparkstonepdx/nook/internal/config"
)

type moveState string

const (
	moveServing  moveState = "serving"  // the apps run here (no file)
	moveStopping moveState = "stopping" // the old server: apps stopped, the last backup is running
	moveStopped  moveState = "stopped"  // the old server: the last backup is done, and the new one is restoring it
	moveMoved    moveState = "moved"    // the old server: the new one was told it may start the apps
	moveArriving moveState = "arriving" // the new server: restoring, or waiting to hear that it may start the apps
	moveUnknown  moveState = "unknown"  // the file can't be read, so nobody knows: the apps stay stopped
)

type moveEvent string

const (
	lastBackupAsked  moveEvent = "last backup asked for"
	lastBackupDone   moveEvent = "last backup done"
	lastBackupFailed moveEvent = "last backup failed"
	startAsked       moveEvent = "the new server asks to start the apps"
	helperStarted    moveEvent = "nook's helper started"
	resumeAsked      moveEvent = "resume"
	resumeConfirmed  moveEvent = "resume, with the other server off"
	arrivalBegan     moveEvent = "restore began"
	arrivalAllowed   moveEvent = "the old server said yes"
)

var (
	errAlreadyMoved = errors.New("the old server has already handed its apps to a new server, and it does that only once. " +
		"If they aren't running on the new server, run nook-admin move resume --other-server-is-off on the server that should run them, with the other one turned off")
	errCalledOff   = errors.New("the move was called off on the old server, so its apps run there")
	errOtherMayRun = errors.New("the other server may be running these apps. Two copies would each get different data. " +
		"Turn the other server off first, then run nook-admin move resume --other-server-is-off")
	errOutOfTurn = errors.New("this server isn't at that step of a move")
)

// nextMoveState is the whole table: the state after event, or why event is refused.
func nextMoveState(state moveState, event moveEvent) (moveState, error) {
	if event == resumeConfirmed {
		return moveServing, nil
	}
	switch state {
	case moveServing:
		switch event {
		case lastBackupAsked:
			return moveStopping, nil
		case arrivalBegan:
			return moveArriving, nil
		case resumeAsked, helperStarted:
			return moveServing, nil
		case lastBackupDone, lastBackupFailed, startAsked:
			return state, errCalledOff
		}
	case moveStopping:
		switch event {
		case lastBackupDone:
			return moveStopped, nil
		case lastBackupFailed, resumeAsked:
			return moveServing, nil
		case helperStarted: // the backup died with the old helper, before the new server heard that it was done
			return moveServing, nil
		}
	case moveStopped:
		switch event {
		case lastBackupAsked:
			return moveStopping, nil
		case startAsked:
			return moveMoved, nil
		case resumeAsked:
			return moveServing, nil
		case helperStarted:
			return state, nil
		}
	case moveMoved:
		switch event {
		case lastBackupAsked, startAsked:
			return state, errAlreadyMoved
		case resumeAsked:
			return state, errOtherMayRun
		case helperStarted:
			return state, nil
		}
	case moveArriving:
		switch event {
		case arrivalBegan:
			return state, nil
		case arrivalAllowed:
			return moveServing, nil
		case resumeAsked:
			return state, errOtherMayRun
		case helperStarted:
			return state, nil
		}
	case moveUnknown:
		switch event {
		case resumeAsked:
			return state, errOtherMayRun
		case helperStarted:
			return state, nil
		}
	}
	return state, errOutOfTurn
}

var moveFile = "/etc/nook/move.json"

type moveRecord struct {
	State moveState `json:"state"`
}

func readMoveState() moveState {
	b, err := os.ReadFile(moveFile)
	if errors.Is(err, os.ErrNotExist) {
		return moveServing
	}
	var record moveRecord
	if err != nil || json.Unmarshal(b, &record) != nil {
		return moveUnknown
	}
	switch record.State {
	case moveStopping, moveStopped, moveMoved, moveArriving:
		return record.State
	}
	return moveUnknown
}

func moveLockPath() string { return filepath.Join(backupDir, "move.lock") }

// moveWork is what goes with a change of state. Changes and their work happen one at a time, so apps being stopped by
// one can't be started half way through by the next.
type moveWork struct {
	beforeSaving func(before moveState) error // its error leaves the state as it was
	afterSaving  func(before moveState) error
}

// moveBy moves the state by event, or says why it can't.
func moveBy(event moveEvent, work moveWork) error {
	os.MkdirAll(backupDir, 0o700)
	lock, err := os.OpenFile(moveLockPath(), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	before := readMoveState()
	after, err := nextMoveState(before, event)
	if err != nil {
		return err
	}
	if work.beforeSaving != nil {
		if err := work.beforeSaving(before); err != nil {
			return err
		}
	}
	if after != before {
		if err := betweenSyncs(func() error { return saveMoveState(after) }); err != nil {
			return err
		}
	}
	if work.afterSaving != nil {
		return work.afterSaving(before)
	}
	return nil
}

// betweenSyncs does work while no sync runs: one that's going finishes first, and the next one sees what changed.
func betweenSyncs(work func() error) error {
	unlock, err := Lock()
	if err != nil {
		return err
	}
	defer unlock()
	return work()
}

// saveMoveState writes the state through to the disk, so a power cut right after can't bring the apps back.
func saveMoveState(state moveState) error {
	if state == moveServing {
		if err := os.Remove(moveFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return syncToDisk(filepath.Dir(moveFile))
	}
	b, err := json.Marshal(moveRecord{State: state})
	if err != nil {
		return err
	}
	if err := config.WriteAtomic(moveFile, append(b, '\n'), 0o600); err != nil {
		return err
	}
	if err := syncToDisk(moveFile); err != nil {
		return err
	}
	return syncToDisk(filepath.Dir(moveFile))
}

func syncToDisk(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// moveGatedUnits are the drop-in folders systemd reads for every app's unit: it cuts a unit's name at each dash.
var moveGatedUnits = []string{"nook-site-.service.d", "nook-cron-.service.d", "nook-cron-.timer.d"}

// ensureMoveGate makes systemd leave every app's units stopped for as long as moveFile is there. It's in place before
// anything stops, and it stays afterwards: with no file it lets everything start.
func ensureMoveGate() error {
	text := "# written by nook: apps stay stopped while this server moves\n[Unit]\nConditionPathExists=!" + moveFile + "\n"
	for _, dir := range moveGatedUnits {
		dir = filepath.Join(config.UnitsDir, dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := config.WriteAtomic(filepath.Join(dir, "50-nook-move.conf"), []byte(text), 0o644); err != nil {
			return err
		}
	}
	if err := systemctl("daemon-reload"); err != nil {
		return fmt.Errorf("systemd couldn't take the setting that keeps apps stopped: %v", err)
	}
	return nil
}

// AppsHeld says why this server's apps have to stay stopped and it can't back up, or nil when they run here.
func AppsHeld() error {
	const howToStart = ". To start them here, see the dashboard's home page or run nook-admin move resume"
	state := readMoveState()
	switch state {
	case moveServing:
		return nil
	case moveStopping, moveStopped:
		return errors.New("this server is moving to another one, so its apps and backups are stopped" + howToStart)
	case moveMoved:
		return errors.New("this server's apps moved to another server, so apps and backups are stopped here" + howToStart)
	case moveArriving:
		return errors.New("a move to this server hasn't finished, so its apps and backups are stopped" + howToStart)
	}
	return errors.New("nook can't read " + moveFile + ", so it can't tell if this server's apps run on another server, and keeps apps and backups stopped here" + howToStart)
}

// MoveResume starts this server's apps here. In a state where the other server may be running them too, it wants to
// hear that the other one is off. From then on this server backs up under a name of its own, so the two can never
// replace each other's backups.
func (h *Host) MoveResume(otherServerIsOff bool) error {
	if readMoveState() == moveArriving { // not while the restore is still putting files in place
		lock, err := lockBackups()
		if err != nil {
			return errors.New("the apps are still being restored here: try again when that's done")
		}
		defer lock.Close()
	}
	event := resumeAsked
	if otherServerIsOff {
		event = resumeConfirmed
	}
	err := moveBy(event, moveWork{
		beforeSaving: func(before moveState) error {
			if before == moveMoved || before == moveArriving || before == moveUnknown {
				if err := takeOwnBackupName(); err != nil {
					return err
				}
			}
			return spendPairCode()
		},
		afterSaving: func(before moveState) error {
			if before == moveArriving {
				return restoreFinish(h, Apps())
			}
			h.startAllApps()
			return nil
		},
	})
	if err != nil {
		return err
	}
	h.say("this server's apps are running again; make a new code to try the move again")
	if id := LoadBackupConfig().ServerID; id != serverID() {
		h.say("its new backups are kept under %s. The ones from before are still there, under %s", id, serverID())
	}
	return nil
}

// recoverMove runs as the helper starts. A last backup that stopped with the old helper never reached the new server,
// so nothing moved and the apps carry on here.
func (h *Host) recoverMove() {
	err := moveBy(helperStarted, moveWork{afterSaving: func(before moveState) error {
		if before == moveStopping {
			h.say("the last backup before a move stopped part way: starting the apps again")
			h.startAllApps()
		}
		return nil
	}})
	if err != nil {
		h.say("move: %v", err)
	}
}
