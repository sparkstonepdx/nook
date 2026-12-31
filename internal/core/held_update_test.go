package core

// Store updates that are unfinished when a move, a backup or a restore puts their app on hold.

import (
	"io"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
)

// updateIn is a server where kettle's update has come as far as state. wants is the version it ends on.
func updateIn(t *testing.T, state updateState) (s *oneAppServer, wants string) {
	t.Helper()
	s = newOneAppServer(t)
	s.installed("kettle")
	s.offer("2.0.0", "kettle")
	check, wants := works, "2.0.0"
	if (pendingUpdate{State: state}).goingBack() {
		check, wants = fails, "1.0.0"
	}
	checks(t, check)
	s.startUpdate("kettle")
	host := New(io.Discard)
	for !in(state)(readInstalled()["kettle"]) {
		if !host.updateStep("kettle") {
			s.mustSync("kettle")
		}
	}
	return s, wants
}

// followed waits until the helper's part has looked at kettle and rests.
func (s *oneAppServer) followed() {
	s.t.Helper()
	follower, err := FollowUpdates(io.Discard)
	if err != nil {
		s.t.Fatal(err)
	}
	rests := func() bool {
		follower.mu.Lock()
		defer follower.mu.Unlock()
		turn, looked := follower.turns["kettle"]
		return looked && turn == turnResting
	}
	s.t.Cleanup(func() {
		follower.queue.Close()
		<-follower.ended
		s.waitUntil("the follower rests", rests)
	})
	s.waitUntil("the follower has looked", rests)
}

// kettleNow is all that a step of the update could change.
type kettleNow struct {
	update  pendingUpdate
	version string
	files   string
	starts  int
}

func (s *oneAppServer) kettle() kettleNow {
	s.t.Helper()
	rec := readInstalled()["kettle"]
	if rec.Update == nil {
		s.t.Fatalf("the update is gone: %+v", rec)
	}
	return kettleNow{update: *rec.Update, version: rec.Version, files: s.files("kettle"), starts: s.starts()}
}

func (s *oneAppServer) endsOn(version string) {
	s.t.Helper()
	rec := s.reaches("kettle", "ended", over)
	if rec.Version != version || s.files("kettle") != version || (rec.Failed != "") != (version == "1.0.0") {
		s.t.Errorf("want %s, got %+v with the files of %s", version, rec, s.files("kettle"))
	}
}

func TestMoveDuringAnUpdate(t *testing.T) {
	for _, state := range updateStates {
		t.Run(string(state), func(t *testing.T) {
			s, wants := updateIn(t, state)
			before := s.kettle()
			s.mustStep("prepare")
			s.watchSites()
			s.followed()
			s.mustStep("start")
			New(io.Discard).advanceUpdate("kettle")
			New(io.Discard).Sync("kettle")
			if now := s.kettle(); now != before {
				t.Fatalf("the old server went on with it: %+v, was %+v", now, before)
			}

			// the same files, as the new server has them after its restore
			s.hold(moveArriving)
			if err := New(io.Discard).MoveResume(true); err != nil {
				t.Fatal(err)
			}
			s.endsOn(wants)
		})
	}
}

func TestHelperStartsWhileHeldDuringAnUpdate(t *testing.T) {
	for _, held := range heldStates {
		for _, state := range updateStates {
			t.Run(string(held)+" "+string(state), func(t *testing.T) {
				s, _ := updateIn(t, state)
				before := s.kettle()
				s.hold(held)
				w := s.watchSites()
				s.followed()
				if now := s.kettle(); now != before {
					t.Errorf("went on with it: %+v, was %+v", now, before)
				}
				w.wantNoSync("the helper started")
			})
		}
	}
}

func TestUpdateGoesOnWhenAMoveIsCalledOff(t *testing.T) {
	for name, way := range waysBack {
		for _, state := range updateStates {
			t.Run(name+" "+string(state), func(t *testing.T) {
				s, wants := updateIn(t, state)
				s.hold(way.from)
				s.watchSites()
				s.followed()
				if err := way.back(New(io.Discard)); err != nil {
					t.Fatal(err)
				}
				s.endsOn(wants)
			})
		}
	}
}

func TestUpdateWaitsForAPausedApp(t *testing.T) {
	for _, state := range updateStates {
		t.Run(string(state), func(t *testing.T) {
			s, wants := updateIn(t, state)
			if !freezeApp("kettle") {
				t.Fatal("not paused")
			}
			before := s.kettle()
			s.watchSites()
			s.followed()
			if now := s.kettle(); now != before {
				t.Errorf("touched a paused app: %+v, was %+v", now, before)
			}
			thawApp("kettle")
			s.endsOn(wants)
		})
	}
}

// S1: a check that failed while something was on hold says nothing about the update.
func TestHoldDuringTheHealthCheck(t *testing.T) {
	nothing := func(*oneAppServer) {}
	for name, hold := range map[string]struct{ during, after func(*oneAppServer) }{
		"backed up":                {func(*oneAppServer) { freezeApp("kettle"); thawApp("kettle") }, nothing},
		"still being backed up":    {func(*oneAppServer) { freezeApp("kettle") }, func(*oneAppServer) { thawApp("kettle") }},
		"its database backed up":   {func(*oneAppServer) { freezeApp("blog"); thawApp("blog") }, nothing},
		"its database still is":    {func(*oneAppServer) { freezeApp("blog") }, func(*oneAppServer) { thawApp("blog") }},
		"its database woke up":     {func(*oneAppServer) { thawApp("blog") }, nothing},
		"moved by itself and back": {func(*oneAppServer) { stopWatching("kettle"); watchAgain("kettle") }, nothing},
		"a move called off": {func(s *oneAppServer) {
			s.mustStep("prepare")
			if err := New(io.Discard).MoveResume(false); err != nil {
				s.t.Error(err)
			}
		}, nothing},
		"a move whose backup failed": {func(s *oneAppServer) {
			s.resticDoes("exit 1")
			if s.step("prepare") == nil {
				s.t.Error("the backup worked")
			}
		}, nothing},
		"a move called off later": {func(s *oneAppServer) { s.mustStep("prepare") }, func(s *oneAppServer) {
			if err := New(io.Discard).MoveResume(false); err != nil {
				s.t.Error(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := updateIn(t, updateChecking)
			if name == "its database woke up" {
				freezeApp("blog")
			}
			var asked atomic.Int64
			checking, answer := make(chan bool), make(chan error)
			checks(t, func(string) error {
				if asked.Add(1) > 1 {
					return nil
				}
				checking <- true
				return <-answer
			})
			s.watchSites()
			stop := s.follow()
			defer stop()
			<-checking
			hold.during(s)
			answer <- errNotAnswering
			hold.after(s)
			s.endsOn("2.0.0")
			if asked.Load() < 2 {
				t.Error("it wasn't checked again")
			}
		})
	}
}

func TestRestoreDuringTheHealthCheck(t *testing.T) {
	s, _ := updateIn(t, updateChecking)
	s.write("restic", "#!/bin/sh\ncase \"$1\" in version) echo 'restic 0.19.1 compiled with go1.24 on linux/amd64';; restore) mkdir -p \"$4"+config.AppsDir+"/kettle/data\";; esac\n")
	os.Chmod(resticBin, 0o755)
	first := true
	checks(t, func(string) error {
		if !first {
			return nil
		}
		first = false
		if err := New(io.Discard).BackupRestoreApp("kettle", "latest"); err != nil {
			t.Error(err)
		}
		return errNotAnswering
	})
	New(io.Discard).advanceUpdate("kettle")
	s.endsOn("2.0.0")
}

// The new server has the update from the last backup, and ends it there. The old one doesn't end it too.
func TestCheckThatPassesAfterTheStopIsNotSaved(t *testing.T) {
	s, _ := updateIn(t, updateChecking)
	before := s.kettle().update
	checks(t, func(string) error { s.mustStep("prepare"); return nil })
	New(io.Discard).advanceUpdate("kettle")
	if now := s.kettle().update; now != before {
		t.Errorf("%+v, was %+v", now, before)
	}
}

func TestUnhealthyUpdateStillGoesBack(t *testing.T) {
	s, _ := updateIn(t, updateChecking)
	freezeApp("kettle")
	thawApp("kettle") // over before the check began
	checks(t, fails)
	s.watchSites()
	s.follow()
	s.endsOn("1.0.0")
}

func TestHoldsWaitForAStepThatIsGoing(t *testing.T) {
	for name, hold := range map[string]func(){
		"move":   func() { moveBy(lastBackupAsked, moveWork{}) },
		"backup": func() { freezeApp("blog") },
	} {
		t.Run(name, func(t *testing.T) {
			newOneAppServer(t)
			finish, err := beginUpdateStep()
			if err != nil {
				t.Fatal(err)
			}
			begun := make(chan bool)
			go func() { hold(); close(begun) }()
			select {
			case <-begun:
				t.Error("began in the middle of a step")
			case <-time.After(100 * time.Millisecond):
			}
			finish()
			<-begun
		})
	}
}

func TestStepsWaitForAHoldThatBegins(t *testing.T) {
	s, _ := updateIn(t, updatePlacing)
	before := s.kettle()
	finish, err := lockUpdateSteps(syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	stepped := make(chan bool, 1)
	go func() { stepped <- New(io.Discard).updateStep("kettle") }()
	select {
	case <-stepped:
		t.Error("a step ran while a move began")
	case <-time.After(100 * time.Millisecond):
		s.hold(moveStopping)
		finish()
		if <-stepped || s.kettle() != before {
			t.Error("a step ran after the move began")
		}
	}
}

// An older nook doesn't know about unfinished updates, and would lose this one.
func TestOlderNewServerDuringAnUpdate(t *testing.T) {
	s, _ := updateIn(t, updateWaiting)
	if err := s.step("stop"); err == nil || !strings.Contains(err.Error(), "still being updated to 2.0.0") {
		t.Errorf("%v", err)
	}
	s.wantState(moveServing)
	if strings.Contains(s.read(s.systemdLog), "\nstop nook-") {
		t.Error("stopped the apps")
	}
}

func TestMoveWaitsForAnInstall(t *testing.T) {
	s := newOneAppServer(t)
	s.offer("1.0.0", "kettle")
	s.canInstall("kettle")
	wait := newAppWait
	newAppWait = 300 * time.Millisecond
	t.Cleanup(func() { newAppWait = wait })
	installed := make(chan error, 1)
	go func() { _, err := New(io.Discard).StoreInstall(InstallOpts{ID: "kettle"}); installed <- err }()
	s.waitUntil("the app is made", func() bool { return fileExists(config.AppsDir + "/kettle") })
	if err := moveBy(lastBackupAsked, moveWork{}); err != nil {
		t.Fatal(err)
	}
	if readInstalled()["kettle"].Update == nil {
		t.Error("the last backup would have half an install")
	}
	if err := <-installed; err != nil {
		t.Error(err)
	}
}

func TestInstallStopsWhenAMoveBeginsDuringItsDownload(t *testing.T) {
	s := newOneAppServer(t)
	s.offer("1.0.0", "kettle")
	s.canInstall("kettle")
	beginning, err := lockUpdateSteps(syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	installed := make(chan error, 1)
	go func() { _, err := New(io.Discard).StoreInstall(InstallOpts{ID: "kettle"}); installed <- err }()
	s.waitUntil("the install has begun", func() bool { return len(StoreJobs()) > 0 })
	s.hold(moveStopping)
	beginning()
	if err := <-installed; err == nil || err.Error() != AppsHeld().Error() {
		t.Errorf("%v", err)
	}
	if _, err := LookupApp("kettle"); err == nil {
		t.Error("made the app after the stop")
	}
}
