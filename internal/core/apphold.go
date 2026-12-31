package core

// One app that has to stay stopped while it moves to another server (appmove.go) or while its data moves to another
// provider (migrate.go). Those keep a record on disk, and the record is what says that the app is held, so it's still
// held after a restart of nook or of the server. Nothing publishes a held app or starts its units.
//
// systemd starts units by itself, as at a restart of the server. So each unit of a held app also gets a condition on a
// file that's there for as long as the app is held.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/sparkstonepdx/nook/internal/config"
)

// heldByMove says why app has to stay stopped, or nil.
func heldByMove(app string) error {
	if err := heldByAppMove(app); err != nil {
		return err
	}
	return heldByDataMove(app)
}

func heldByAppMove(app string) error {
	if record := readAppMove(app); record.State.holds() {
		return errors.New(record.whyHeld())
	}
	return nil
}

func heldByDataMove(app string) error {
	if move, ok := readMigration(app); ok && move.State.holds() {
		return fmt.Errorf("%s is stopped while its data moves to %s", app, move.To)
	}
	return nil
}

// notMoving refuses what would change an app while it moves: the other server has its copy already, so the change
// would be lost.
func notMoving(app string) error {
	if record := readAppMove(app); record.State.active() {
		return errors.New(record.whyHeld())
	}
	return nil
}

func movingDataOf(app string) error {
	if move, ok := readMigration(app); ok && !move.State.ended() {
		return fmt.Errorf("%s's data is moving to %s. Try again when that's done", app, move.To)
	}
	return nil
}

// notInAnyMove is for what can't happen during either kind of move.
func notInAnyMove(app string) error {
	if err := notMoving(app); err != nil {
		return err
	}
	return movingDataOf(app)
}

// anyMoveGoing says which app is moving, for what has to wait until none is.
func anyMoveGoing() error {
	for _, job := range AppMoveJobs() {
		if !job.State.Ended() {
			return fmt.Errorf("%s is moving to another server. Let that finish or call it off first", job.App)
		}
	}
	for _, app := range recordedApps(appMovesDir()) {
		if err := notMoving(app); err != nil {
			return fmt.Errorf("%w. Let that move finish or call it off first", err)
		}
	}
	for _, app := range recordedApps(migrationsDir()) {
		if err := movingDataOf(app); err != nil {
			return err
		}
	}
	return nil
}

func heldPath(app string) string { return filepath.Join(config.HeldDir, app) }

func appUnits(app string) []string {
	var units []string
	for _, site := range RunningSites(app) {
		units = append(units, UnitName(app, site))
	}
	for _, job := range CronJobs(app) {
		units = append(units, CronUnit(app, job)+".timer", CronUnit(app, job)+".service")
	}
	return units
}

func holdCondition(unit string) string {
	return filepath.Join(config.UnitsDir, unit+".d", "50-nook-held.conf")
}

// stopAndHold stops everything app runs, and has systemd leave it stopped until startHeld.
func (h *Host) stopAndHold(app string) error {
	os.MkdirAll(config.HeldDir, 0o700)
	if err := writeToDisk(heldPath(app), nil); err != nil {
		return err
	}
	units := appUnits(app)
	text := "# written by nook: this app stays stopped while it moves\n[Unit]\nConditionPathExists=!" + heldPath(app) + "\n"
	for _, unit := range units {
		os.MkdirAll(filepath.Dir(holdCondition(unit)), 0o755)
		if err := config.WriteAtomic(holdCondition(unit), []byte(text), 0o644); err != nil {
			return err
		}
	}
	if err := systemctl("daemon-reload"); err != nil {
		return fmt.Errorf("systemd couldn't take the setting that keeps %s stopped: %v", app, err)
	}
	noteHold()
	for _, unit := range units {
		if err := systemctl("stop", unit); err != nil {
			return fmt.Errorf("systemd couldn't stop %s: %v", unit, err)
		}
	}
	return nil
}

func dropHold(app string, units []string) error {
	for _, unit := range units {
		os.Remove(holdCondition(unit))
		os.Remove(filepath.Dir(holdCondition(unit))) // stays when there's something else in it
	}
	if err := os.Remove(heldPath(app)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// startHeld undoes stopAndHold, and has what arrived in between published. The app's record says by now that it runs
// here.
func (h *Host) startHeld(app string) error {
	if err := dropHold(app, appUnits(app)); err != nil {
		return err
	}
	systemctl("daemon-reload")
	watchAgain(app)
	noteHold()
	if AppsHeld() == nil {
		for _, site := range RunningSites(app) {
			systemctl("start", UnitName(app, site))
		}
		for _, job := range CronJobs(app) {
			systemctl("start", CronUnit(app, job)+".timer")
		}
	}
	askForSync(app)
	return nil
}

// moveNews wakes whoever waits for a move to get further. Only the helper changes the records.
var moveNews = struct {
	mu   sync.Mutex
	next chan struct{}
}{next: make(chan struct{})}

// nextMoveNews is closed at the next change. Ask for it before looking at the record.
func nextMoveNews() <-chan struct{} {
	moveNews.mu.Lock()
	defer moveNews.mu.Unlock()
	return moveNews.next
}

func tellMoveNews() {
	moveNews.mu.Lock()
	defer moveNews.mu.Unlock()
	close(moveNews.next)
	moveNews.next = make(chan struct{})
}
