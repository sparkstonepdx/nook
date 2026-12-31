package core

// A store update is unfinished from the moment its package is ready until the new version is known to work, or the
// one before it is back. That can take as long as nook's other work does, so where it is lives in the app's store
// record, and pendingUpdate.State only moves through Installed.afterEvent. The helper takes it from step to step
// (store_follow.go); after a restart of the helper, a nook update or a reboot it goes on from the saved state.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
)

type updateState string

const (
	updatePlacing      updateState = "placing"      // unpacking the new version beside the site
	updateSwapping     updateState = "swapping"     // its folder is known, and may or may not be in place yet
	updateWaiting      updateState = "waiting"      // in place, until it's live or can't be
	updateChecking     updateState = "checking"     // live, and its health check is running
	updatePlacingBack  updateState = "placingBack"  // the same three, for the version before
	updateSwappingBack updateState = "swappingBack" //
	updateWaitingBack  updateState = "waitingBack"  //
)

var updateStates = []updateState{updatePlacing, updateSwapping, updateWaiting, updateChecking, updatePlacingBack, updateSwappingBack, updateWaitingBack}

type updateEventName string

const (
	updateStaged    updateEventName = "unpacked" // with the new folder's version, and the one it replaces
	updateSwapped   updateEventName = "swapped in"
	updateNotPlaced updateEventName = "couldn't be put in place" // with why
	updateLive      updateEventName = "live"
	updateNotLive   updateEventName = "can't go live" // with why
	updatePassed    updateEventName = "check passed"
	updateUnhealthy updateEventName = "check failed" // with why
	updateReplaced  updateEventName = "other files deployed"
	updateRestored  updateEventName = "server restored" // from a backup: the folders are new ones
)

var updateEvents = []updateEventName{updateStaged, updateSwapped, updateNotPlaced, updateLive, updateNotLive, updatePassed, updateUnhealthy, updateReplaced, updateRestored}

type updateEvent struct {
	name    updateEventName
	version string
	before  string
	why     string
}

// pendingUpdate is an update, or an install, whose outcome isn't known yet.
type pendingUpdate struct {
	ID       string      `json:"id"`
	State    updateState `json:"state"`
	Install  bool        `json:"install,omitempty"` // nothing to go back to: a failed check is a warning
	Apt      bool        `json:"apt,omitempty"`     // its Debian packages stay on the new version whatever happens
	To       string      `json:"to"`
	Package  string      `json:"package"`            // the new version's file in storeDir
	Previous string      `json:"previous,omitempty"` // and the one before it, kept until the outcome is known
	Version  string      `json:"version,omitempty"`  // the folder this update put, or is putting, in place
	Before   string      `json:"before,omitempty"`   // the folder that one replaces
	Kind     string      `json:"kind"`
	Health   string      `json:"health,omitempty"`
	Why      string      `json:"why,omitempty"` // why it's going back
}

// updateOutcome is how an update ended, for the Store and for your phone.
type updateOutcome struct {
	problem string // empty when it worked
	warning string // an install that's kept, though it doesn't work yet
	notify  bool
}

func (p pendingUpdate) goingBack() bool {
	return p.State == updatePlacingBack || p.State == updateSwappingBack || p.State == updateWaitingBack
}

// afterEvent is where event takes a record's unfinished update. The outcome is nil until it's known, and then the
// update is gone from the record. An event that means nothing in a state changes nothing.
func (r Installed) afterEvent(event updateEvent, now time.Time) (Installed, *updateOutcome) {
	if r.Update == nil {
		return r, nil
	}
	pending := *r.Update
	r.Update = &pending
	if event.name == updateRestored {
		pending.State = map[bool]updateState{true: updatePlacingBack, false: updatePlacing}[pending.goingBack()]
		pending.Version, pending.Before = "", ""
		return r, nil
	}
	goBack := func() (Installed, *updateOutcome) {
		if pending.Install {
			r.Update = nil
			return r, &updateOutcome{warning: r.App + " is installed, but it isn't working yet: " + event.why}
		}
		pending.State, pending.Why = updatePlacingBack, event.why
		return r, nil
	}
	switch pending.State {
	case updatePlacing:
		switch event.name {
		case updateStaged:
			pending.State, pending.Version, pending.Before = updateSwapping, event.version, event.before
		case updateNotPlaced:
			return r.updateFailed(pending.To + " couldn't be put in place, so nothing changed. What went wrong: " + event.why)
		}
	case updateSwapping:
		switch event.name {
		case updateSwapped:
			pending.State = updateWaiting
		case updateNotPlaced:
			return r.updateFailed(pending.To + " couldn't be put in place, so nothing changed. What went wrong: " + event.why)
		case updateReplaced:
			return r.updateOvertaken()
		}
	case updateWaiting:
		switch event.name {
		case updateLive:
			pending.State = updateChecking
		case updateNotLive:
			return goBack()
		case updateReplaced:
			return r.updateOvertaken()
		}
	case updateChecking:
		switch event.name {
		case updatePassed:
			return r.updateWorked(now)
		case updateUnhealthy:
			return goBack()
		case updateReplaced:
			return r.updateOvertaken()
		}
	case updatePlacingBack:
		switch event.name {
		case updateStaged:
			pending.State, pending.Version, pending.Before = updateSwappingBack, event.version, event.before
		case updateNotPlaced:
			return r.updateFailed(r.couldNotGoBack(event.why))
		}
	case updateSwappingBack:
		switch event.name {
		case updateSwapped:
			pending.State = updateWaitingBack
		case updateNotPlaced:
			return r.updateFailed(r.couldNotGoBack(event.why))
		case updateReplaced:
			return r.updateOvertaken()
		}
	case updateWaitingBack:
		switch event.name {
		case updateLive:
			return r.updateFailed(r.wentBack())
		case updateNotLive:
			return r.updateFailed(r.couldNotGoBack(event.why))
		case updateReplaced:
			return r.updateOvertaken()
		}
	}
	return r, nil
}

func (r Installed) updateWorked(now time.Time) (Installed, *updateOutcome) {
	if !r.Update.Install {
		r.Version, r.Package, r.Updated = r.Update.To, r.Update.Package, now.UTC().Format(time.RFC3339)
	}
	r.LastError, r.Failed, r.Update = "", "", nil
	return r, &updateOutcome{}
}

func (r Installed) updateFailed(problem string) (Installed, *updateOutcome) {
	if r.Update.Install { // only after a restore: the app is there, and couldn't be checked
		r.Update = nil
		return r, &updateOutcome{warning: problem}
	}
	r.LastError = problem
	if r.Update.Apt {
		r.Version = r.Update.To
	} else {
		r.Failed = r.Update.To
	}
	r.Update = nil
	return r, &updateOutcome{problem: problem, notify: true}
}

// updateOvertaken: whoever deployed since decides what runs, so nothing is checked or rolled back.
func (r Installed) updateOvertaken() (Installed, *updateOutcome) {
	problem := fmt.Sprintf("Other files were deployed to %s during this update, so nook stopped the update and left those files in place", r.Site)
	if r.Update.goingBack() { // it's known not to work: not tried again by itself
		r.LastError, r.Failed = fmt.Sprintf("%s didn't work: %s. %s", r.Update.To, r.Update.Why, problem), r.Update.To
	}
	install := r.Update.Install
	r.Update = nil
	if install {
		return r, &updateOutcome{}
	}
	return r, &updateOutcome{problem: problem}
}

func (r Installed) wentBack() string {
	if r.Update.Apt {
		return fmt.Sprintf("%s didn't work, so nook put the app's own files back. Its Debian packages stay on %s, because those can't go back. What went wrong: %s", r.Update.To, r.Update.To, r.Update.Why)
	}
	return fmt.Sprintf("%s didn't work, so nook went back to %s. What went wrong: %s", r.Update.To, r.Version, r.Update.Why)
}

func (r Installed) couldNotGoBack(why string) string {
	return fmt.Sprintf("%s didn't work, and going back to %s didn't work either. What went wrong with %s: %s. With going back: %s. The app's logs may say more", r.Update.To, r.Version, r.Update.To, r.Update.Why, why)
}

// ---- the record on disk ----

// changeInstalled is the only way store.json is written: one change at a time, each made to what's there now. Its
// lock is held just for that. Nothing may take the server-wide lock inside it.
func changeInstalled(change func(map[string]Installed) error) error {
	unlock, err := lockInstalled()
	if err != nil {
		return err
	}
	defer unlock()
	installed := readInstalled()
	before, _ := json.Marshal(installed)
	if err := change(installed); err != nil {
		return err
	}
	if after, _ := json.Marshal(installed); string(after) == string(before) {
		return nil
	}
	return writeInstalled(installed)
}

func lockInstalled() (unlock func(), err error) {
	os.MkdirAll(config.StateDir, 0o700)
	file, err := os.OpenFile(filepath.Join(config.StateDir, "store.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		file.Close()
		return nil, err
	}
	return func() { file.Close() }, nil
}

func stillUpdating(rec Installed) error {
	return fmt.Errorf("%s is still being updated to %s. nook finishes that first: it checks that the new version works, and goes back if it doesn't", rec.App, rec.Update.To)
}

// beginUpdate hands an update whose packages are in storeDir to the helper.
func beginUpdate(app string, pending pendingUpdate) error {
	id := make([]byte, updateIDBytes)
	rand.Read(id)
	pending.ID = hex.EncodeToString(id)
	finish, err := beginUpdateStep()
	if err != nil {
		return err
	}
	defer finish()
	if err := AppsHeld(); err != nil {
		return err
	}
	return changeInstalled(func(installed map[string]Installed) error {
		rec, ok := installed[app]
		switch {
		case !ok:
			return fmt.Errorf("%s was deleted", app)
		case rec.Update != nil:
			return stillUpdating(rec)
		case isUnwatched(app) || notInAnyMove(app) != nil:
			return fmt.Errorf("%s is being moved or restored. Update it when that's done", app)
		}
		rec.Update = &pending
		installed[app] = rec
		return nil
	})
}

const updateIDBytes = 8

// noPendingUpdate says why app can't be moved now. After stopWatching, no update can begin.
func noPendingUpdate(app string) error {
	return changeInstalled(func(installed map[string]Installed) error {
		if rec := installed[app]; rec.Update != nil {
			return stillUpdating(rec)
		}
		return nil
	})
}

// restartUpdatesAfterRestore starts unfinished updates over: the backup's folders are new ones here.
func restartUpdatesAfterRestore() error {
	return changeInstalled(func(installed map[string]Installed) error {
		for app, rec := range installed {
			installed[app], _ = rec.afterEvent(updateEvent{name: updateRestored}, time.Now())
		}
		return nil
	})
}

var errNoUpdate = errors.New("that update is over")

// moveUpdate saves where event takes the update that pending was read from. It reports false when the record has
// moved on since: the app was deleted, or this isn't its update any more.
func (h *Host) moveUpdate(app string, pending pendingUpdate, event updateEvent) bool {
	var outcome *updateOutcome
	var after Installed
	err := changeInstalled(func(installed map[string]Installed) error {
		rec, ok := installed[app]
		if !ok || rec.Update == nil || *rec.Update != pending {
			return errNoUpdate
		}
		after, outcome = rec.afterEvent(event, time.Now())
		if outcome != nil { // first: if nook stops right here, the record still has the update, and this happens again
			finishJob(rec, *outcome)
		}
		installed[app] = after
		return nil
	})
	if err != nil {
		if !errors.Is(err, errNoUpdate) {
			h.say("%s: couldn't save how far its update is: %v", app, err)
		}
		return false
	}
	if outcome != nil {
		h.updateEnded(after, pending, *outcome)
	}
	return true
}
