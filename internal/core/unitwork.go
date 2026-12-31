package core

// What systemd still has to do for an app. A sync finds that out by comparing files that it then changes, so it puts
// it in the app's publishing record before it changes them, and takes it out once systemd has done it. A sync that was
// killed in between leaves it there for the next one.

import (
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/publishing"
)

func cronTimer(app, site string) string   { return CronUnit(app, site) + ".timer" }
func cronService(app, site string) string { return CronUnit(app, site) + ".service" }

func runningUnits(app string) []string {
	var units []string
	for _, site := range RunningSites(app) {
		units = append(units, UnitName(app, site))
	}
	return units
}

// hasUnit is also true for a site whose service was only half removed.
func hasUnit(app, site string) bool {
	return fileExists(filepath.Join(config.UnitsDir, UnitName(app, site))) || PortOf(app, site) > 0
}

// workOnUnits has systemd do what app's record says is left, and takes out what it did. It leaves the units in leave,
// and starts nothing of an app that's stopped to be moved or restored: the sync at the end of that does.
func workOnUnits(app string, record *publishing.Record, reload bool, leave map[string]bool, save func()) error {
	units := slices.Sorted(maps.Keys(record.Unfinished))
	stopped := isUnwatched(app)
	for _, unit := range units {
		reload = reload || record.Unfinished[unit] == publishing.Removed
	}
	if reload {
		if err := systemdAnswers("daemon-reload"); err != nil {
			return err
		}
	}
	for _, unit := range units {
		work := record.Unfinished[unit]
		if stopped && work != publishing.Removed {
			continue
		}
		if leave[unit] && (work != publishing.Removed || fileExists(filepath.Join(config.UnitsDir, unit))) {
			continue
		}
		var err error
		switch work {
		case publishing.Restart:
			err = errors.Join(systemdAnswers("enable", unit), systemdAnswers("restart", unit))
		case publishing.Run:
			err = systemdAnswers("start", "--no-block", unit)
		}
		if err != nil {
			return err
		}
		delete(record.Unfinished, unit)
		save()
	}
	return nil
}

// systemdAnswers asks systemd for something and waits for its answer. A no is an answer too: the unit's own state and
// log say what's wrong with it. The error is for a systemctl that was killed or never ran.
func systemdAnswers(ask ...string) error {
	err := systemctl(ask...)
	var ended *exec.ExitError
	if err == nil || errors.As(err, &ended) && ended.Exited() {
		return nil
	}
	return fmt.Errorf("systemctl %s: %w", strings.Join(ask, " "), err)
}

// boundApp is another app that has to restart, because a runtime it's bound to changed.
type boundApp struct {
	record       publishing.Record
	lastOneDied  bool // its own last sync did, and still has to be done again
	reload       bool
	save         func()
	runningSites []string
}

// needRestart notes that everything another app runs has to restart. nil when there's no such app.
func (h *Host) needRestart(app string) *boundApp {
	u, err := LookupApp(app)
	if err != nil {
		return nil
	}
	bound := &boundApp{runningSites: RunningSites(app)}
	bound.record, _ = publishing.Read(app)
	bound.lastOneDied, bound.reload = bound.record.Unfinished != nil, len(bound.record.Unfinished) > 0
	bound.save = func() {
		if err := publishing.Write(app, u.GID, bound.record); err != nil {
			h.say("%s: couldn't note what has to restart: %v", app, err)
		}
	}
	bound.record.Need(publishing.Restart, runningUnits(app)...)
	bound.save()
	return bound
}

func (h *Host) restartBound(apps map[string]*boundApp) error {
	for _, app := range slices.Sorted(maps.Keys(apps)) {
		bound := apps[app]
		if err := workOnUnits(app, &bound.record, bound.reload, nil, bound.save); err != nil {
			return err
		}
		if !bound.lastOneDied {
			bound.record.End()
			bound.save()
		}
		if len(bound.runningSites) > 0 && len(bound.record.Unfinished) == 0 {
			h.say("%s: restarted %s", app, strings.Join(bound.runningSites, ", "))
		}
	}
	return nil
}
