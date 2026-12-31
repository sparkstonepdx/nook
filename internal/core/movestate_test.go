package core

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/rpc"
)

func TestMoveTable(t *testing.T) {
	const refused = moveState("refused")
	events := []moveEvent{lastBackupAsked, lastBackupDone, lastBackupFailed, startAsked, helperStarted, resumeAsked, resumeConfirmed, arrivalBegan, arrivalAllowed}
	table := map[moveState][]moveState{
		moveServing:  {moveStopping, refused, refused, refused, moveServing, moveServing, moveServing, moveArriving, refused},
		moveStopping: {refused, moveStopped, moveServing, refused, moveServing, moveServing, moveServing, refused, refused},
		moveStopped:  {moveStopping, refused, refused, moveMoved, moveStopped, moveServing, moveServing, refused, refused},
		moveMoved:    {refused, refused, refused, refused, moveMoved, refused, moveServing, refused, refused},
		moveArriving: {refused, refused, refused, refused, moveArriving, refused, moveServing, moveArriving, moveServing},
		moveUnknown:  {refused, refused, refused, refused, moveUnknown, refused, moveServing, refused, refused},
	}
	for state, row := range table {
		for i, event := range events {
			got, err := nextMoveState(state, event)
			if row[i] == refused {
				if err == nil || got != state {
					t.Errorf("%s, %s: got %s, %v, want it refused", state, event, got, err)
				}
			} else if err != nil || got != row[i] {
				t.Errorf("%s, %s: got %s, %v, want %s", state, event, got, err, row[i])
			}
		}
	}
}

// G1: both servers back up under one name after a move, and the daily clean-up keeps only the newest of each day.
func TestOldServerStopsBackingUpAfterAMove(t *testing.T) {
	s := newOneAppServer(t)
	h := New(&strings.Builder{})
	s.mustStep("prepare")
	s.mustStep("start")
	before := s.read(s.resticLog)
	if err := h.BackupRun("scheduled"); err == nil {
		t.Error("the old server backed up after the move")
	}
	if _, err := h.backupOne(LoadBackupConfig(), "blog"); err == nil {
		t.Error("the old server backed up one app after the move")
	}
	if after := s.read(s.resticLog); after != before {
		t.Fatalf("restic ran on the old server after the move:\n%s", strings.TrimPrefix(after, before))
	}
	if status := GetBackupStatus(); !status.AppsHeld {
		t.Error("the backup status doesn't say that backups are off")
	}
}

// G1: calling the move off before the new server starts brings backups back, under the same name.
func TestBackupsStartAgainWhenAMoveIsCalledOff(t *testing.T) {
	s := newOneAppServer(t)
	h := New(&strings.Builder{})
	s.mustStep("prepare")
	if err := h.MoveResume(false); err != nil {
		t.Fatal(err)
	}
	if err := h.BackupRun("scheduled"); err != nil {
		t.Fatal(err)
	}
	if id := LoadBackupConfig().ServerID; id != "srv-1" {
		t.Errorf("backs up as %s, want srv-1: the new server never started", id)
	}
	if err := s.step("start"); !errors.Is(err, errCalledOff) {
		t.Errorf("the new server may still start the apps: %v", err)
	}
}

// Once the new server runs, starting the old one again can't touch the backups of the new one.
func TestStartingTheOldServerAgainKeepsItsBackupsApart(t *testing.T) {
	s := newOneAppServer(t)
	h := New(&strings.Builder{})
	s.mustStep("prepare")
	s.mustStep("start")
	if err := h.MoveResume(false); !errors.Is(err, errOtherMayRun) {
		t.Fatalf("started the apps without asking about the other server: %v", err)
	}
	s.wantState(moveMoved)
	if s.appsRun() {
		t.Fatal("the apps started")
	}
	if err := h.MoveResume(true); err != nil {
		t.Fatal(err)
	}
	if !s.appsRun() {
		t.Error("the apps didn't start")
	}
	before := s.read(s.resticLog)
	if err := h.BackupRun("scheduled"); err != nil {
		t.Fatal(err)
	}
	if ran := strings.TrimPrefix(s.read(s.resticLog), before); strings.Contains(ran, "--host srv-1 ") || !strings.Contains(ran, "forget --host srv-1-") {
		t.Errorf("wrote under the new server's name:\n%s", ran)
	}
	if serverID() != "srv-1" {
		t.Error("its id for linked servers changed")
	}
	before = s.read(s.resticLog)
	if _, err := BackupSnapshots("blog", ""); err != nil {
		t.Fatal(err)
	}
	if ran := strings.TrimPrefix(s.read(s.resticLog), before); !strings.Contains(ran, "--host srv-1 ") || !strings.Contains(ran, "--host srv-1-") {
		t.Errorf("the backups from before the move aren't listed:\n%s", ran)
	}
}

// G8: the stop is on disk, systemd is told to honour it, and a restart of nook or the server doesn't undo it.
func TestStopHoldsAcrossARestart(t *testing.T) {
	for _, steps := range [][]string{{"prepare"}, {"prepare", "start"}} {
		s := newOneAppServer(t)
		for _, step := range steps {
			s.mustStep(step)
		}
		want := readMoveState()
		New(&strings.Builder{}).recoverMove()
		s.wantState(want)
		if s.appsRun() {
			t.Errorf("%s: the apps started again", want)
		}
		for _, unit := range moveGatedUnits {
			if gate := s.read(filepath.Join(config.UnitsDir, unit, "50-nook-move.conf")); !strings.Contains(gate, "\nConditionPathExists=!"+moveFile+"\n") {
				t.Errorf("%s: nothing keeps %s stopped at a restart: %q", want, unit, gate)
			}
		}
		if err := New(&strings.Builder{}).SiteOp("blog", "web", "start"); err == nil || err.Error() != AppsHeld().Error() {
			t.Errorf("%s: said it started a site that has to stay stopped: %v", want, err)
		}
	}
}

// G8: nook restarts during the last backup. The new server never heard it was done, so the old one carries on.
func TestAppsStartAgainWhenTheLastBackupDies(t *testing.T) {
	s := newOneAppServer(t)
	if err := moveBy(lastBackupAsked, moveWork{}); err != nil {
		t.Fatal(err)
	}
	New(&strings.Builder{}).recoverMove()
	s.wantState(moveServing)
	if !s.appsRun() {
		t.Error("the apps are still stopped")
	}
	if err := s.step("start"); err == nil {
		t.Error("the new server may start the apps too")
	}
}

func TestLastBackupFails(t *testing.T) {
	s := newOneAppServer(t)
	s.resticDoes("echo no space >&2; exit 1")
	if err := s.step("prepare"); err == nil || !strings.Contains(err.Error(), "running again") {
		t.Fatalf("prepare: %v", err)
	}
	s.wantState(moveServing)
	if !s.appsRun() {
		t.Error("the apps are still stopped")
	}
}

// Everything that can be refused is refused while the apps still run.
func TestPrepareStopsNothingWhenItCannotGoOn(t *testing.T) {
	refusals := map[string]func(s *oneAppServer){
		"a backup is running": func(s *oneAppServer) {
			lock, err := lockBackups()
			if err != nil {
				s.t.Fatal(err)
			}
			s.t.Cleanup(func() { lock.Close() })
		},
		"systemd can't hold the apps": func(s *oneAppServer) { s.script("systemctl", `echo "$*" >> `+s.systemdLog+`; exit 1`) },
	}
	for why, set := range refusals {
		s := newOneAppServer(t)
		set(s)
		if err := s.step("prepare"); err == nil {
			t.Errorf("%s: went on", why)
		}
		s.wantState(moveServing)
		if strings.Contains(s.read(s.systemdLog), "stop ") {
			t.Errorf("%s: stopped the apps", why)
		}
	}
}

// G8: the connection broke and the new server asks again: it gets the answer of the backup that's running.
func TestAskingAgainWaitsForTheSameBackup(t *testing.T) {
	s := newOneAppServer(t)
	started, letGo := s.holdBackup()
	answers := make(chan error, 2)
	go func() { answers <- s.step("prepare") }()
	started()
	go func() { answers <- s.step("prepare") }()
	select {
	case err := <-answers:
		t.Fatalf("answered before the backup was done: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	letGo()
	for range 2 {
		if err := <-answers; err != nil {
			t.Error(err)
		}
	}
	s.wantState(moveStopped)
	if s.appsRun() {
		t.Error("the apps started again")
	}
}

func TestResumeDuringTheLastBackup(t *testing.T) {
	s := newOneAppServer(t)
	started, letGo := s.holdBackup()
	answer := make(chan error, 1)
	go func() { answer <- s.step("prepare") }()
	started()
	if err := New(&strings.Builder{}).MoveResume(false); err != nil {
		t.Fatal(err)
	}
	letGo()
	if err := <-answer; !errors.Is(err, errCalledOff) {
		t.Errorf("the new server was told to go on: %v", err)
	}
	s.wantState(moveServing)
	if !s.appsRun() {
		t.Error("the apps are stopped")
	}
}

// A new server on an older nook starts its apps after "stop" without asking, so the old one counts as moved at once.
func TestOlderNewServer(t *testing.T) {
	s := newOneAppServer(t)
	s.mustStep("stop")
	s.wantState(moveMoved)
	for _, step := range []string{"hello", "stop", "prepare", "start"} {
		if err := s.step(step); !errors.Is(err, errAlreadyMoved) {
			t.Errorf("%s again: %v", step, err)
		}
	}
}

// Only one new server gets a yes, and a long restore doesn't lose it when the code runs out.
func TestStartIsAllowedOnce(t *testing.T) {
	s := newOneAppServer(t)
	s.mustStep("prepare")
	writePair(pairState{Hash: pairHash("code"), Expires: time.Now().Add(-time.Hour).Unix()})
	if _, err := New(&strings.Builder{}).PairStep("another", "start"); err == nil {
		t.Error("another code got a yes")
	}
	s.mustStep("start")
	if err := s.step("start"); !errors.Is(err, errAlreadyMoved) {
		t.Errorf("a second yes: %v", err)
	}
}

func TestMoveFileThatCannotBeRead(t *testing.T) {
	for _, text := range []string{"", "{", `{"state":"something newer"}`} {
		s := newOneAppServer(t)
		s.write("move.json", text)
		s.wantState(moveUnknown)
		h := New(&strings.Builder{})
		before := s.starts()
		h.recoverMove()
		if s.starts() != before || h.BackupRun("scheduled") == nil {
			t.Errorf("%q: started the apps or backed up without knowing whether another server runs them", text)
		}
		if err := h.MoveResume(true); err != nil {
			t.Fatal(err)
		}
		s.wantState(moveServing)
	}
}

// pair.json as an older nook leaves it. Its "stopped" is no guide: it stays set after a failed backup, and the new
// server restored a copy of it.
func TestPairFileFromAnOlderNook(t *testing.T) {
	s := newOneAppServer(t)
	b, _ := json.Marshal(map[string]any{"hash": pairHash("code"), "expires": time.Now().Add(time.Hour).Unix(), "stopped": 1})
	s.write("pair.json", string(b))
	s.wantState(moveServing)
	if err := New(&strings.Builder{}).BackupRun("scheduled"); err != nil {
		t.Error(err)
	}
	s.mustStep("hello")
}

// G8: the helper gave every request 10 minutes, so a longer last backup never got its answer through.
func TestMoveStepHasNoTimeLimit(t *testing.T) {
	s := newOneAppServer(t)
	started, letGo := s.holdBackup()
	oldLimit := helperTimeLimit
	helperTimeLimit = 200 * time.Millisecond
	t.Cleanup(func() { helperTimeLimit = oldLimit })
	socket := filepath.Join(s.dir, "helper.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			handleHelper(c.(*net.UnixConn), os.Getuid())
		}
	}()
	go func() {
		started()
		time.Sleep(2 * helperTimeLimit)
		letGo()
	}()
	resp, err := rpc.Call(socket, rpc.Request{Op: "pairStep", Params: map[string]string{"step": "stop"}, Secret: "code"}, helperTimeLimit)
	if err != nil || resp.Error != "" {
		t.Fatalf("no answer to a last backup longer than the limit: %+v %v", resp, err)
	}
}

// An app moved here from a linked server couldn't start, and its old copy would be deleted.
func TestNoAppMovesOntoAServerThatMovedAway(t *testing.T) {
	newOneAppServer(t)
	if err := saveMoveState(moveMoved); err != nil {
		t.Fatal(err)
	}
	repo := LoadBackupConfig().Repo
	for _, ask := range []AppMoveAsk{{Step: stepCanArrive, Repo: repo}, {Step: string(arriveAsked), Bundle: &AppBundle{App: "shop", From: "srv-2", Repo: repo, Snapshot: "4f2a9c1e"}}} {
		ask.App, ask.ID = "shop", "one"
		if answer := New(&strings.Builder{}).AppMoveStep(ask); answer.Refused != AppsHeld().Error() || answer.State != appNotMoving {
			t.Errorf("%s: %+v", ask.Step, answer)
		}
	}
}
