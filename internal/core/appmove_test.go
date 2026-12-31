package core

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/grants"
	"github.com/sparkstonepdx/nook/internal/rpc"
)

func TestAppMoveTable(t *testing.T) {
	const no = appMoveState("refused")
	events := []appMoveEventName{leaveAsked, appBackedUp, appNotBackedUp, releaseAsked, backAsked, finishAsked, appRemoved, appReturned,
		arriveAsked, appRestored, appNotRestored, appStartAsked, appWorks, appDoesNotWork, abandonAsked, appHalted, appDiscarded,
		startByHand, startByHandSure, removeByHand}
	table := map[appMoveState][]appMoveState{
		appNotMoving:   {appStopping, no, no, no, appStayed, no, no, no, appRestoring, no, no, no, no, no, appAbandoned, no, no, no, no, no},
		appStopping:    {appStopping, appStopped, appReturning, no, appReturning, no, no, no, no, no, no, no, no, no, no, no, no, appReturning, appReturning, no},
		appStopped:     {appStopped, no, no, appMovedAway, appReturning, no, no, no, no, no, no, no, no, no, no, no, no, appReturning, appReturning, no},
		appMovedAway:   {appMovedAway, no, no, appMovedAway, appReturning, appRemoving, no, no, no, no, no, no, no, no, no, no, no, no, appReturning, appRemoving},
		appRemoving:    {no, no, no, appRemoving, no, appRemoving, appGone, no, no, no, no, no, no, no, no, no, no, no, no, appRemoving},
		appGone:        {no, no, no, no, no, appGone, no, no, no, no, no, no, no, no, no, no, no, no, no, no},
		appReturning:   {no, no, no, no, appReturning, no, no, appStayed, no, no, no, no, no, no, no, no, no, appReturning, appReturning, no},
		appStayed:      {no, no, no, no, appStayed, no, no, no, no, no, no, no, no, no, no, no, no, no, no, no},
		appRestoring:   {no, no, no, no, no, no, no, no, appRestoring, appReady, appDiscarding, no, no, no, appDiscarding, no, no, no, no, appDiscarding},
		appReady:       {no, no, no, no, no, no, no, no, appReady, no, no, appStarting, no, no, appDiscarding, no, no, no, appStarting, appDiscarding},
		appStarting:    {no, no, no, no, no, no, no, no, appStarting, no, no, appStarting, appArrived, appHalting, appHalting, no, no, no, no, no},
		appArrived:     {no, no, no, no, no, no, no, no, appArrived, no, no, appArrived, no, no, no, no, no, no, no, no},
		appHalting:     {no, no, no, no, no, no, no, no, no, no, no, no, no, no, appHalting, appDiscarding, no, no, no, appHalting},
		appDiscarding:  {no, no, no, no, no, no, no, no, no, no, no, no, no, no, appDiscarding, no, appAbandoned, no, no, appDiscarding},
		appAbandoned:   {no, no, no, no, no, no, no, no, no, no, no, no, no, no, appAbandoned, no, no, no, no, no},
		appMoveUnknown: {no, no, no, no, no, no, no, no, no, no, no, no, no, no, no, no, no, no, appReturning, no},
	}
	if len(table) != len(appMoveTable) {
		t.Fatalf("%d states here, %d in nook", len(table), len(appMoveTable))
	}
	for state, row := range table {
		for i, event := range events {
			record := appMoveRecord{ID: "one", App: "blog", State: state}
			after, err := record.afterAppMoveEvent(appMoveEvent{name: event, id: "one"})
			want := row[i]
			if want == no {
				want = state
				if err == nil {
					t.Errorf("%s, %s: not refused", state, event)
				} else if err.Error() == "" {
					t.Errorf("%s, %s: doesn't say why", state, event)
				}
			} else if err != nil {
				t.Errorf("%s, %s: %v", state, event, err)
			}
			if after.State != want {
				t.Errorf("%s, %s: %s, want %s", state, event, after.State, want)
			}
		}
	}
}

// A step of another move doesn't touch one that's going, and starts from nothing when the last one is over.
func TestAppMoveStepsBelongToTheirMove(t *testing.T) {
	for state := range appMoveTable {
		record := appMoveRecord{ID: "one", App: "blog", State: state, Why: "earlier"}
		after, err := record.afterAppMoveEvent(appMoveEvent{name: leaveAsked, id: "two"})
		if state.active() && (err == nil || after.State != state || after.ID != "one") {
			t.Errorf("%s: another move took over: %+v", state, after)
		}
		if !state.active() && (err != nil || after.State != appStopping || after.ID != "two" || after.Why != "") {
			t.Errorf("%s: a new move: %+v %v", state, after, err)
		}
	}
}

func TestAppMoveJobTable(t *testing.T) {
	const no = appJobState("refused")
	events := []appJobEvent{stepDone, stepRefused, runsThere, callOffAsked}
	table := map[appJobState][]appJobState{
		jobLeaving:    {jobArriving, jobGoingBack, no, jobGoingBack},
		jobArriving:   {jobReleasing, jobCallingOff, no, jobCallingOff},
		jobReleasing:  {jobStarting, jobCallingOff, no, jobCallingOff},
		jobStarting:   {jobRemoving, jobCallingOff, no, jobCallingOff},
		jobRemoving:   {jobMoved, jobMoved, no, no},
		jobMoved:      {no, no, no, no},
		jobCallingOff: {jobGoingBack, no, jobRemoving, jobCallingOff},
		jobGoingBack:  {jobStayed, jobStayed, no, jobGoingBack},
		jobStayed:     {no, no, no, no},
	}
	if len(table) != len(appMoveJobTable) {
		t.Fatalf("%d states here, %d in nook", len(table), len(appMoveJobTable))
	}
	for state, row := range table {
		for i, event := range events {
			job := AppMoveJob{State: state}
			err := job.moveBy(event, "why")
			want := row[i]
			if want == no {
				want = state
			}
			if (err != nil) != (row[i] == no) || job.State != want {
				t.Errorf("%s, %s: %s %v, want %s", state, event, job.State, err, row[i])
			}
		}
	}
}

// moving has blog, on the old server's side, in a state of its move.
func (s *oneAppServer) moving(state appMoveState) {
	s.t.Helper()
	if state.holds() {
		if err := New(io.Discard).stopAndHold("blog"); err != nil {
			s.t.Fatal(err)
		}
	}
	if err := saveAppMove(appMoveRecord{ID: "one", App: "blog", State: state, Other: "admin.beta.example", Snapshot: "4f2a9c1e"}); err != nil {
		s.t.Fatal(err)
	}
}

func (s *oneAppServer) isFromTheStore() {
	changeInstalled(func(installed map[string]Installed) error {
		installed["blog"] = Installed{App: "blog", Site: "web", Version: "1.0.0"}
		return nil
	})
}

func (s *oneAppServer) wantAppMove(want appMoveState) {
	s.t.Helper()
	s.waitUntil("blog's move is "+string(want), func() bool { return readAppMove("blog").State == want && appMovesRest() })
}

func appMovesRest() bool {
	for _, turns := range []*appTurns{&appMoveTurns, &appReturnTurns, &migrationTurns} {
		turns.mu.Lock()
		for _, turn := range turns.turns {
			if turn != turnResting {
				turns.mu.Unlock()
				return false
			}
		}
		turns.mu.Unlock()
	}
	return true
}

var appHeldStates = []appMoveState{appStopping, appStopped, appMovedAway, appMoveUnknown}

// Everything that can start an app, tried while its move says it must not.
func TestNothingStartsAnAppThatMoves(t *testing.T) {
	for _, state := range appHeldStates {
		t.Run(string(state), func(t *testing.T) {
			s := newOneAppServer(t)
			s.moving(state)
			before := s.starts()
			w := s.watchSites()
			s.deploy("blog", "api", "run", programBody)
			w.lookedAt("blog")
			w.wantNoSync("a change in sites/")
			h := New(io.Discard)
			s.closeHelperWatcher()
			if err := h.SyncAll(); err != nil {
				t.Errorf("Sync all: %v", err)
			}
			h.startAllApps()
			for what, err := range map[string]error{
				"Check now":  h.CheckNow("blog"),
				"start":      h.SiteOp("blog", "web", "start"),
				"a setting":  h.EnvApply("blog", Scope{Kind: "app"}, map[string]string{"A": "b"}, nil, true),
				"a restore":  h.BackupRestoreApp("blog", "latest"),
				"delete":     h.Delete("blog", "blog"),
				"limits":     h.SetLimits("blog", "1G", "", ""),
				"login":      h.SetLogin("blog", true),
				"a port":     h.GrantPorts("blog", []PublicPort{{Number: 25}}, false),
				"a domain":   h.Grant(true, grants.Grant{App: "blog", Kind: "domain", Name: "blog.example.org"}),
				"bind":       h.Bind("blog", "postgres", "", nil),
				"unbind":     h.Unbind("blog", "postgres"),
				"an update":  h.StoreUpdate("blog", false),
				"a new app":  checkNameFree("blog"),
				"a new move": h.canLeave("blog"),
			} {
				if err == nil || err.Error() != readAppMove("blog").whyHeld() {
					t.Errorf("%s: %v", what, err)
				}
			}
			if s.starts() != before {
				t.Errorf("started:\n%s", s.read(s.systemdLog))
			}
			if WatchSites(); watcherState("blog") != "inactive" {
				t.Errorf("the dashboard says that watching its files is %s", watcherState("blog"))
			}
			s.isFromTheStore()
			if err := beginUpdate("blog", pendingUpdate{To: "2.0.0"}); err == nil || !strings.Contains(err.Error(), "being moved") {
				t.Errorf("an update whose download finished: %v", err)
			}
		})
	}
}

// What's deployed to an app that has left would be deleted with the old copy.
func TestDeployToAnAppThatMovesIsRefused(t *testing.T) {
	s := newOneAppServer(t)
	secret, _, err := TokenCreate("blog", "ci", "")
	if err != nil {
		t.Fatal(err)
	}
	s.moving(appStopped)
	const conflict = 409
	for what, resp := range map[string]rpc.Response{
		"deploy":   DispatchDeploy(&rpc.Request{Secret: secret, Params: map[string]string{"site": "web"}}, nil),
		"undeploy": undeploy(&rpc.Request{Secret: secret, Params: map[string]string{"site": "web"}}),
	} {
		if resp.Status != conflict || !strings.Contains(resp.Error, "moving to admin.beta.example") {
			t.Errorf("%s: %+v", what, resp)
		}
	}
	if resp := ciEnv(&rpc.Request{Secret: secret, Set: map[string]string{"A": "b"}}); !strings.Contains(resp.Error, "moving to") {
		t.Errorf("env: %+v", resp)
	}
}

// systemd starts units by itself, as at a restart of the server: it's told not to for as long as the app is held.
func TestSystemdLeavesAHeldAppStopped(t *testing.T) {
	s := newOneAppServer(t)
	s.deploy("blog", "tidy", "run", programBody, "nook.json", `{"kind": "cron", "schedule": "daily"}`)
	s.mustSync("blog")
	units := []string{blogUnit, CronUnit("blog", "tidy") + ".timer", CronUnit("blog", "tidy") + ".service"}
	custom := filepath.Join(filepath.Dir(holdCondition(blogUnit)), "mine.conf")
	s.testServer.write(custom, "[Service]\nNice=5\n")
	s.moving(appStopped)
	for _, unit := range units {
		if text := s.read(holdCondition(unit)); !strings.Contains(text, "\nConditionPathExists=!"+heldPath("blog")+"\n") || !fileExists(heldPath("blog")) {
			t.Errorf("nothing keeps %s stopped at a restart: %q", unit, text)
		}
		if s.calls("stop "+unit) != 1 {
			t.Errorf("%s wasn't stopped", unit)
		}
	}
	if err := New(io.Discard).AppMoveByHand("blog", "start", false); err != nil {
		t.Fatal(err)
	}
	s.wantAppMove(appStayed)
	for _, unit := range units {
		if fileExists(holdCondition(unit)) || fileExists(heldPath("blog")) {
			t.Errorf("%s stays stopped at the next restart", unit)
		}
	}
	if !s.appsRun() || !fileExists(syncAskedPath("blog")) {
		t.Error("blog isn't running again")
	}
	if !fileExists(custom) {
		t.Error("deleted a setting that isn't nook's")
	}
}

func TestAppMoveByHand(t *testing.T) {
	for _, c := range []struct {
		state   appMoveState
		do      string
		sure    bool
		want    appMoveState
		refused bool
	}{
		{appStopped, "start", false, appStayed, false},
		{appMovedAway, "start", false, appMovedAway, true}, // the other server may run it
		{appMovedAway, "start", true, appStayed, false},
		{appMovedAway, "remove", false, appMovedAway, true}, // nobody said that the other server has it
		{appMovedAway, "remove", true, appGone, false},
		{appStopped, "remove", true, appStopped, true}, // the other server can't be running it
		{appMoveUnknown, "start", false, appMoveUnknown, true},
		{appMoveUnknown, "start", true, appStayed, false},
	} {
		s := newOneAppServer(t)
		s.moving(c.state)
		err := New(io.Discard).AppMoveByHand("blog", c.do, c.sure)
		if (err != nil) != c.refused {
			t.Errorf("%s, %s, sure %v: %v", c.state, c.do, c.sure, err)
		}
		s.wantAppMove(c.want)
		if gone := !fileExists(filepath.Join(config.AppsDir, "blog")); gone != (c.want == appGone) {
			t.Errorf("%s, %s: gone %v", c.state, c.do, gone)
		}
	}
	if err := New(io.Discard).AppMoveByHand("robin", "start", true); err == nil {
		t.Error("an app that isn't moving")
	}
}

// Whatever can be refused is refused before anything stops.
func TestAppCannotLeave(t *testing.T) {
	for why, set := range map[string]func(s *oneAppServer){
		"being backed up":         func(s *oneAppServer) { freezeApp("blog") },
		"or restored":             func(s *oneAppServer) { stopWatching("blog") },
		"is moving to another on": func(s *oneAppServer) { s.hold(moveStopped) },
		"already running": func(s *oneAppServer) {
			lock, err := lockBackups()
			if err != nil {
				s.t.Fatal(err)
			}
			s.t.Cleanup(func() { lock.Close() })
		},
		"still being updated": func(s *oneAppServer) {
			changeInstalled(func(installed map[string]Installed) error {
				installed["blog"] = Installed{App: "blog", Update: &pendingUpdate{To: "2.0.0"}}
				return nil
			})
		},
		"no backups set up": func(s *oneAppServer) { os.Remove(backupEnv) },
		"uses postgres": func(s *oneAppServer) {
			writeBindings([]Binding{{App: "blog", Interface: "postgres", Provider: "app:pg/pg"}})
		},
		"data is moving": func(s *oneAppServer) {
			saveMigration(Migration{App: "blog", From: "app:pg/pg", To: "app:pg-17/pg", State: dataStarting})
		},
		"shop's data is moving": func(s *oneAppServer) {
			saveMigration(Migration{App: "shop", From: "app:pg/pg", To: "app:blog/web", State: dataCopying})
		},
	} {
		s := newOneAppServer(t)
		set(s)
		for _, step := range []string{stepCanLeave, string(leaveAsked)} {
			if answer := New(io.Discard).AppMoveStep(AppMoveAsk{App: "blog", ID: "one", Step: step}); !strings.Contains(answer.Refused, why) || answer.State != appNotMoving {
				t.Errorf("%s, %s: %+v", why, step, answer)
			}
		}
		if s.calls("stop "+blogUnit) > 0 {
			t.Errorf("%s: stopped it", why)
		}
	}
}

func TestAppCannotArrive(t *testing.T) {
	s := newOneAppServer(t)
	repo := LoadBackupConfig().Repo
	good := AppBundle{App: "shop", From: "srv-2", Repo: repo, Snapshot: "4f2a9c1e"}
	for why, change := range map[string]func(*AppBundle){
		"already has an app":     func(b *AppBundle) { b.App = "blog" },
		"different places":       func(b *AppBundle) { b.Repo = "s3:elsewhere" },
		"isn't shop's settings":  func(b *AppBundle) { b.Files = map[string]string{"/etc/passwd": ""} },
		"a grant that isn't":     func(b *AppBundle) { b.Grants = []grants.Grant{{App: "blog", Kind: "sub", Name: "example.com"}} },
		"which snapshot has the": func(b *AppBundle) { b.Snapshot = "--help" },
	} {
		bundle := good
		change(&bundle)
		if answer := New(io.Discard).AppMoveStep(AppMoveAsk{App: bundle.App, ID: "one", Step: string(arriveAsked), Bundle: &bundle}); !strings.Contains(answer.Refused, why) || answer.State != appNotMoving {
			t.Errorf("%s: %+v", why, answer)
		}
	}
	// a second move of the same app doesn't disturb the first, and nobody else gets the name
	saveAppMove(appMoveRecord{ID: "one", App: "shop", State: appReady, Other: "admin.alpha.example"})
	if answer := New(io.Discard).AppMoveStep(AppMoveAsk{App: "shop", ID: "two", Step: string(arriveAsked), Bundle: &good}); answer.Refused == "" || answer.ID != "one" || answer.State != appReady {
		t.Errorf("two moves at once: %+v", answer)
	}
	if _, err := New(io.Discard).Create(CreateOpts{Name: "shop"}); err == nil || !strings.Contains(err.Error(), "moving here from admin.alpha.example") {
		t.Errorf("made an app with the name of one that's arriving: %v", err)
	}
	s.waitUntil("nothing goes on", appMovesRest)
}

// The settings of one site were in the bundle and then refused as not the app's own, so such an app could never move.
func TestOneSitesSettingsMoveToo(t *testing.T) {
	newOneAppServer(t)
	h := New(io.Discard)
	for _, scope := range []Scope{{"site", "web"}, {"previews", "web"}} {
		if err := h.EnvApply("blog", scope, map[string]string{"A": "b"}, nil, false); err != nil {
			t.Fatal(err)
		}
	}
	bundle, err := appBundle(appMoveRecord{App: "blog", Snapshot: "4f2a9c1e"})
	if err != nil {
		t.Fatal(err)
	}
	if err := bundle.check(); err != nil {
		t.Error(err)
	}
	for _, scope := range []Scope{{"site", "web"}, {"previews", "web"}} {
		if _, there := bundle.Files[scope.path("blog")]; !there {
			t.Errorf("%s isn't in it", scope)
		}
	}
}

// The clean-up after a backup keeps the newest one of each day: another one would push out the one that's moving.
func TestDailyBackupLeavesAMovingAppOut(t *testing.T) {
	s := newOneAppServer(t)
	s.moving(appStopped)
	if err := New(io.Discard).BackupRun("scheduled"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s.read(s.resticLog), "--tag app:blog") {
		t.Error("backed up blog during its move")
	}
}

func TestWholeServerWaitsForItsMoves(t *testing.T) {
	for what, set := range map[string]func(s *oneAppServer){
		"an app's":      func(s *oneAppServer) { s.moving(appStopped) },
		"a job's":       func(s *oneAppServer) { saveAppMoveJob(testJob(jobStarting)) },
		"an app's data": func(s *oneAppServer) { saveMigration(Migration{App: "blog", To: "app:pg/pg", State: dataUndoing}) },
	} {
		s := newOneAppServer(t)
		set(s)
		if err := s.step("prepare"); err == nil || !strings.Contains(err.Error(), "moving") {
			t.Errorf("%s: %v", what, err)
		}
		s.wantState(moveServing)
	}
}

// An address the app may not use there is for a person to allow. Its data is there and the rest runs, so the move goes
// on, and the old copy stays.
func TestOldCopyIsKeptWhenAnAddressIsRefused(t *testing.T) {
	s := newOneAppServer(t)
	s.deploy("blog", "api", "run", programBody)
	s.mustSync("blog")
	os.WriteFile(config.GrantsFile, []byte("blog host api.example.com\n"), 0o644) // "web" may not use web.example.com here
	os.Remove(filepath.Join(config.StateDir, "blog--web.id"))
	saveAppMove(appMoveRecord{ID: "one", App: "blog", State: appStarting, Sites: []string{"api", "web"}})
	works := updateWorks
	updateWorks = func(string, string, CatalogApp) error { return nil }
	t.Cleanup(func() { updateWorks = works })
	recoverAppMoves()
	s.wantAppMove(appArrived)
	if why := readAppMove("blog").Why; !strings.Contains(why, "isn't allowed to use web.example.com") {
		t.Errorf("why: %q", why)
	}

	asked := s.fakeServers(map[string]AppMoveAnswer{
		string(appStartAsked): {State: appArrived, Why: "not allowed"}, stepToken: {State: appArrived, Token: "nook:new"},
	})
	runAppMoveTest(t, testJob(jobStarting))
	s.waitUntil("it's over", func() bool { return AppMoveJobs()[0].State.Ended() })
	if job := AppMoveJobs()[0]; job.State != jobMoved || job.Kept != "not allowed" || job.Token != "nook:new" {
		t.Errorf("job: %+v", job)
	}
	if slices.Contains(asked(), string(finishAsked)) {
		t.Error("deleted the old copy")
	}
}

// Such a move ended as "moved" with the app running nowhere.
func TestAppGoesBackWhenNoneOfItsAddressesAreAllowed(t *testing.T) {
	newOneAppServer(t)
	os.WriteFile(config.GrantsFile, nil, 0o644)
	os.Remove(filepath.Join(config.StateDir, "blog--web.id"))
	refused, err := New(io.Discard).startArrived(appMoveRecord{ID: "one", App: "blog", State: appStarting, Sites: []string{"web"}})
	if err == nil || !strings.Contains(err.Error(), "isn't allowed to use web.example.com") {
		t.Errorf("refused %q, err %v", refused, err)
	}
}

// Its addresses are under the default domain, which is another one on the new server. It couldn't use that one, so it
// stayed off there.
func TestAppMayUseTheNewServersDefaultDomain(t *testing.T) {
	sub := func(domain string) grants.Grant { return grants.Grant{App: "blog", Kind: "sub", Name: domain} }
	newOneAppServer(t)
	bundle, err := appBundle(appMoveRecord{App: "blog", Snapshot: "4f2a9c1e"})
	if err != nil {
		t.Fatal(err)
	}
	if got := bundle.defaultDomainHere("new.example"); !slices.Equal(got, []grants.Grant{sub("new.example")}) {
		t.Errorf("an app under the old server's default domain: %v", got)
	}
	bundle.Grants = []grants.Grant{sub("its-own.example")}
	if got := bundle.defaultDomainHere("new.example"); len(got) != 0 {
		t.Errorf("an app that couldn't use the old server's: %v", got)
	}
}

func TestAppCannotArriveWithoutADefaultDomain(t *testing.T) {
	s := newOneAppServer(t)
	s.testServer.write(config.ConfigFile, "PORT_MIN=20000\nPORT_MAX=29999\n")
	answer := New(io.Discard).AppMoveStep(AppMoveAsk{App: "shop", Step: stepCanArrive, Repo: LoadBackupConfig().Repo})
	if !strings.Contains(answer.Refused, "no default domain") {
		t.Errorf("%+v", answer)
	}
}

const testJobID = "0123456789abcdef01234567"

type lockedLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *lockedLines) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
}

func (l *lockedLines) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.lines)
}

func testJob(state appJobState) AppMoveJob {
	return AppMoveJob{ID: testJobID, App: "blog", From: "srv-8", FromName: "admin.alpha.example", To: "srv-9", ToName: "admin.beta.example", State: state}
}

func runAppMoveTest(t *testing.T, job AppMoveJob) {
	t.Helper()
	if err := saveAppMoveJob(job); err != nil {
		t.Fatal(err)
	}
	runAppMove(job.ID)
	t.Cleanup(func() {
		appMoveJobMu.Lock()
		os.Remove(appMoveJobPath(job.ID))
		appMoveJobMu.Unlock()
		tellMoveNews()
	})
}

// fakeServers answers each step as answers says, for the job's own move, and an error for any other.
func (s *oneAppServer) fakeServers(answers map[string]AppMoveAnswer) (asked func() []string) {
	before := askAppMoveServer
	var steps lockedLines
	askAppMoveServer = func(server string, j AppMoveJob, ask AppMoveAsk) (AppMoveAnswer, error) {
		steps.add(ask.Step)
		answer, ok := answers[ask.Step]
		if !ok {
			return answer, errors.New("no answer")
		}
		if answer.ID == "" {
			answer.ID = j.ID
		}
		return answer, nil
	}
	s.t.Cleanup(func() {
		s.waitUntil("the job is let go", func() bool { _, running := runningAppMoves.Load(testJobID); return !running })
		askAppMoveServer = before
	})
	return steps.all
}

// What each server's answer means to the job.
func TestAppMoveAnswers(t *testing.T) {
	appMoveJobs := []struct {
		name    string
		state   appJobState
		answers map[string]AppMoveAnswer
		want    appJobState
		problem string
	}{
		{"called off on the old server before it was given up", jobReleasing, map[string]AppMoveAnswer{
			string(releaseAsked): {State: appStayed, Refused: "called off", Why: "a person called it off"},
			string(abandonAsked): {State: appDiscarding}, string(backAsked): {State: appStayed}}, jobStayed, ""},
		{"started by hand on the old server, while the new one runs it", jobRemoving, map[string]AppMoveAnswer{
			stepToken: {State: appArrived}, string(finishAsked): {State: appStayed, Refused: "a person called it off"}}, jobMoved, "doesn't run on both"},
		{"it runs there already", jobCallingOff, map[string]AppMoveAnswer{
			string(abandonAsked): {State: appArrived, Refused: "blog runs here"}, stepToken: {State: appArrived}, string(finishAsked): {State: appGone}}, jobMoved, ""},
		{"the new server couldn't stop it: it may still run there", jobCallingOff, map[string]AppMoveAnswer{
			string(abandonAsked): {State: appStarting, Refused: "no space left on device"}, string(backAsked): {State: appStayed}}, jobCallingOff, "no space left"},
		{"the new server couldn't write down that it's called off", jobCallingOff, map[string]AppMoveAnswer{
			string(abandonAsked): {State: appReady, Problem: "no space left on device"}, string(backAsked): {State: appStayed}}, jobCallingOff, "no space left"},
		{"the old server couldn't write down that it takes it back", jobGoingBack, map[string]AppMoveAnswer{
			string(backAsked): {State: appMovedAway, Problem: "no space left on device"}}, jobGoingBack, "no space left"},
		{"the new server is busy with another move of it", jobCallingOff, map[string]AppMoveAnswer{
			string(abandonAsked): {ID: "another", State: appArrived, Refused: "blog runs here"}, string(backAsked): {State: appStayed}}, jobStayed, ""},
		{"still stopping it there", jobCallingOff, map[string]AppMoveAnswer{
			string(abandonAsked): {State: appHalting, Problem: "couldn't stop it"}}, jobCallingOff, "couldn't stop it"},
		{"the new server can't read its record", jobCallingOff, map[string]AppMoveAnswer{
			string(abandonAsked): {State: appMoveUnknown, Refused: "can't read"}}, jobCallingOff, "can't read"},
		{"no answer", jobStarting, nil, jobStarting, "no answer"},
	}
	for _, c := range appMoveJobs {
		t.Run(c.name, func(t *testing.T) {
			s := newOneAppServer(t)
			s.fakeServers(c.answers)
			runAppMoveTest(t, testJob(c.state))
			s.waitUntil("the job gets there", func() bool {
				job, _ := readAppMoveJob(testJobID)
				return job.State == c.want && strings.Contains(job.Problem, c.problem)
			})
		})
	}
}

func TestAppMoveNeedsBothServersToKnowHow(t *testing.T) {
	s := newOneAppServer(t)
	linkTest(t)
	before := askAppMoveServer
	t.Cleanup(func() { askAppMoveServer = before })
	for _, old := range []string{serverID(), "srv-9"} {
		askAppMoveServer = func(server string, j AppMoveJob, ask AppMoveAsk) (AppMoveAnswer, error) {
			if server == old {
				return AppMoveAnswer{}, errors.New(`unknown operation "appMoveStep"`)
			}
			return AppMoveAnswer{}, nil
		}
		_, err := StartAppMove("blog", "", "srv-9", "sam")
		if err == nil || !strings.Contains(err.Error(), "runs an older nook") || !strings.Contains(err.Error(), "still runs") {
			t.Errorf("%s: %v", old, err)
		}
	}
	if len(AppMoveJobs()) > 0 || s.calls("stop "+blogUnit) > 0 {
		t.Error("began")
	}
	// and an older dashboard is told so, before anything stops
	for _, op := range []string{"appMoveOut", "appMoveIn"} {
		if resp := Dispatch(&rpc.Request{Op: op, Params: map[string]string{"app": "blog"}}); !strings.Contains(resp.Error, "Update nook") {
			t.Errorf("%s: %+v", op, resp)
		}
	}
	if s.calls("stop "+blogUnit) > 0 {
		t.Error("stopped it")
	}
}

func TestOneMoveOfAnAppAtATime(t *testing.T) {
	s := newOneAppServer(t)
	linkTest(t)
	s.fakeServers(map[string]AppMoveAnswer{stepCanLeave: {}, stepCanArrive: {}})
	job := testJob(jobArriving)
	job.From = serverID()
	runAppMoveTest(t, job)
	if _, err := StartAppMove("blog", "", "srv-9", "sam"); err == nil || !strings.Contains(err.Error(), "already moving to admin.beta.example") {
		t.Error(err)
	}
	if _, err := StartAppMove("blog", "", "", "sam"); err == nil {
		t.Error("moved it to the server it's on")
	}
	s.waitUntil("the job says what's wrong", func() bool { return AppMoveJobs()[0].Problem != "" })
	if err := PutAwayAppMove(testJobID); err != nil { // nobody answers, and a person gives up
		t.Error(err)
	}
	s.waitUntil("the job is let go", func() bool { _, running := runningAppMoves.Load(testJobID); return !running })
	saveAppMoveJob(testJob(jobStarting))
	if err := PutAwayAppMove(testJobID); err == nil {
		t.Error("put away a move that's going")
	}
	if err := CallOffAppMove("../../etc/nook/config"); err == nil {
		t.Error("took a path for a move")
	}
}

// Started by hand, because the old server is gone: there's nothing to go back to, so nothing is deleted.
func TestAppStartedByHandStaysWhenItDoesNotWork(t *testing.T) {
	s := newOneAppServer(t)
	works := updateWorks
	updateWorks = func(string, string, CatalogApp) error { return errors.New("no answer") }
	t.Cleanup(func() { updateWorks = works })
	saveAppMove(appMoveRecord{ID: "one", App: "blog", State: appReady, Sites: []string{"web"}})
	if err := New(io.Discard).AppMoveByHand("blog", "start", false); !errors.Is(err, errOtherMayRunApp) {
		t.Errorf("without asking about the other server: %v", err)
	}
	if err := New(io.Discard).AppMoveByHand("blog", "start", true); err != nil {
		t.Fatal(err)
	}
	s.wantAppMove(appArrived)
	if why := readAppMove("blog").Why; !strings.Contains(why, "no answer") || !fileExists(filepath.Join(config.AppsDir, "blog")) {
		t.Errorf("why: %q", why)
	}
}

// Waking an app that was paused only for its last backup would hold up starting it again.
func TestStoppedAppIsNotPausedForItsBackup(t *testing.T) {
	s := newOneAppServer(t)
	if answer := New(io.Discard).AppMoveStep(AppMoveAsk{App: "blog", ID: "one", Step: string(leaveAsked)}); answer.State != appStopped || answer.Bundle == nil {
		t.Fatalf("%+v", answer)
	}
	if strings.Contains(s.read(s.systemdLog), "freeze") {
		t.Error("paused it")
	}
}

// A second token for a lost answer replaces the first, which nobody ever saw.
func TestTokenForALostAnswer(t *testing.T) {
	newOneAppServer(t)
	saveAppMove(appMoveRecord{ID: "one", App: "blog", State: appArrived})
	ask := AppMoveAsk{App: "blog", ID: "one", Step: stepToken}
	first, second := New(io.Discard).AppMoveStep(ask), New(io.Discard).AppMoveStep(ask)
	if first.Token == "" || second.Token == "" || first.Token == second.Token || len(TokenList("blog")) != 1 {
		t.Errorf("%q %q %+v", first.Token, second.Token, TokenList("blog"))
	}
	if app, ok := TokenApp(second.Token); !ok || app != "blog" {
		t.Error("the second one doesn't work")
	}
	ask.ID = "two"
	if answer := New(io.Discard).AppMoveStep(ask); answer.Token != "" {
		t.Error("made one for another move")
	}
}

func TestDeletingAnAppStopsItsJobs(t *testing.T) {
	s := newOneAppServer(t)
	s.deploy("blog", "tidy", "run", programBody, "nook.json", `{"kind": "cron", "schedule": "daily"}`)
	s.mustSync("blog")
	if err := New(io.Discard).Delete("blog", "blog"); err != nil {
		t.Fatal(err)
	}
	if len(CronJobs("blog")) > 0 || s.calls("disable --now "+CronUnit("blog", "tidy")+".timer") != 1 {
		t.Error("its job goes on every day")
	}
}

// A server that can't save a step hasn't refused it: taken for a refusal, the app could start on both servers.
func TestStepThatCannotBeSavedIsAskedAgain(t *testing.T) {
	s := newOneAppServer(t)
	for state, step := range map[appMoveState]appMoveEventName{appStarting: abandonAsked, appReady: abandonAsked, appStopped: releaseAsked, appMovedAway: backAsked} {
		s.moving(state)
		saveBefore := writeAppMove
		writeAppMove = func(string, []byte) error { return errors.New("no space left on device") }
		answer := New(io.Discard).AppMoveStep(AppMoveAsk{App: "blog", ID: "one", Step: string(step)})
		writeAppMove = saveBefore
		if answer.Refused != "" || !strings.Contains(answer.Problem, "no space left") || answer.State != state || answer.ID != "one" {
			t.Errorf("%s, %s: %+v", state, step, answer)
		}
	}
}
