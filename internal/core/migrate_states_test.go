package core

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
)

func TestMigrationTable(t *testing.T) {
	const no = migrationState("refused")
	events := []migrationEvent{dataCopied, dataNotCopied, dataSwitched, dataNotSwitch, dataSettled, dataUndone, dataStarted, dataCallOff, dataHelperDied}
	table := map[migrationState][]migrationState{
		dataCopying:   {dataSwitching, dataUndoing, no, no, no, no, no, dataUndoing, dataUndoing},
		dataSwitching: {no, no, dataSettling, dataUndoing, no, no, no, no, dataSwitching},
		dataSettling:  {no, no, no, no, dataStarting, no, no, no, dataSettling},
		dataUndoing:   {no, no, no, no, no, dataStarting, no, dataUndoing, dataUndoing},
		dataStarting:  {no, no, no, no, no, no, dataEnded, dataStarting, dataStarting},
		dataEnded:     {no, no, no, no, no, no, no, no, dataEnded},
	}
	for state, row := range table {
		for i, event := range events {
			got, err := nextMigrationState(state, event)
			want := row[i]
			if want == no {
				want = state
			}
			if got != want || (err != nil) != (row[i] == no) {
				t.Errorf("%s, %s: %s %v, want %s", state, event, got, err, row[i])
			}
		}
	}
}

const (
	oldData, newData = "app:pg-16/pg", "app:pg-17/pg"
	blogJob          = "nook-cron-blog--tidy"
)

// dataServer is a oneAppServer whose blog gets its database from pg-16, with pg-17 beside it.
type dataServer struct {
	*oneAppServer
	hooks lockedLines
	copy  func(ctx context.Context) error // the export and the import
}

func newDataServer(t *testing.T) *dataServer {
	t.Helper()
	s := &dataServer{oneAppServer: newOneAppServer(t), copy: func(context.Context) error { return nil }}
	hook, copyHooks := runProviderHook, runMigrateHooks
	t.Cleanup(func() { runProviderHook, runMigrateHooks = hook, copyHooks })
	runProviderHook = func(app, site, run string, b Binding) (string, error) {
		s.hooks.add(run + " " + app)
		if run == "./provision.sh" {
			return "DATABASE_URL=postgres://" + app, nil
		}
		return "", nil
	}
	runMigrateHooks = func(ctx context.Context, src, dst Provider, _, _ Binding) (int64, error) {
		s.hooks.add("copy " + src.app + " " + dst.app)
		return 1, s.copy(ctx)
	}
	for app, version := range map[string]string{"pg-16": "16", "pg-17": "17"} {
		s.app(app)
		s.deploy(app, "pg", "run", programBody, "nook.json", `{"kind": "service", "provides": {"postgres": {"version": "`+version+`", "env": {"DATABASE_URL": ""},
			"provision": "./provision.sh", "deprovision": "./deprovision.sh", "export": "./export.sh", "import": "./import.sh"}}}`)
		s.mustSync(app)
	}
	s.deploy("blog", "tidy", "run", programBody, "nook.json", `{"kind": "cron", "schedule": "daily"}`)
	s.mustSync("blog")
	if err := New(io.Discard).Bind("blog", "postgres", oldData, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.waitUntil("nothing goes on", appMovesRest) })
	return s
}

func (s *dataServer) ended() Migration {
	s.t.Helper()
	s.waitUntil("the move is over", func() bool { move, ok := readMigration("blog"); return ok && move.State.ended() && appMovesRest() })
	move, _ := readMigration("blog")
	return move
}

// uses says which provider blog is bound to, and checks that its env says the same.
func (s *dataServer) uses() string {
	s.t.Helper()
	provider := readBindings()[0].Provider
	app, _ := splitAppProvider(provider)
	if env := s.read(servicesEnvPath("blog")); !strings.Contains(env, "postgres://"+app) {
		s.t.Errorf("bound to %s, and its settings say:\n%s", provider, env)
	}
	return provider
}

func (s *dataServer) wantRunning() {
	s.t.Helper()
	if !s.appsRun() || fileExists(heldPath("blog")) {
		s.t.Error("blog doesn't run")
	}
	calls := s.read(s.systemdLog)
	if strings.LastIndex(calls, "start "+blogJob+".timer") < strings.LastIndex(calls, "stop "+blogJob+".timer") {
		s.t.Error("its job doesn't run")
	}
}

// holdCopy makes the copy wait, and says when it's going.
func (s *dataServer) holdCopy() (started <-chan struct{}, letGo func()) {
	begun, goOn := make(chan struct{}), make(chan struct{})
	s.copy = func(ctx context.Context) error {
		close(begun)
		select {
		case <-goOn:
			return nil
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
	return begun, func() { close(goOn) }
}

func TestDataMoves(t *testing.T) {
	s := newDataServer(t)
	if err := StartMigrate("blog", "postgres", "pg-17"); err != nil {
		t.Fatal(err)
	}
	if move := s.ended(); move.Error != "" || move.Old != nil || move.New != nil {
		t.Errorf("%+v", move)
	}
	if s.uses() != newData {
		t.Error("blog uses the old one")
	}
	s.wantRunning()
	if hooks := strings.Join(s.hooks.all(), ", "); hooks != "./provision.sh pg-16, ./provision.sh pg-17, copy pg-16 pg-17, ./deprovision.sh pg-16" {
		t.Error(hooks)
	}
}

// G11: what blog writes during the copy would be lost, so nothing may start it until the copy is over.
func TestNothingStartsAnAppWhileItsDataMoves(t *testing.T) {
	s := newDataServer(t)
	started, letGo := s.holdCopy()
	if err := StartMigrate("blog", "postgres", "pg-17"); err != nil {
		t.Fatal(err)
	}
	<-started
	for _, unit := range []string{blogUnit, blogJob + ".timer", blogJob + ".service"} {
		if s.calls("stop "+unit) != 1 {
			t.Errorf("%s runs during the copy", unit)
		}
		if !strings.Contains(s.read(holdCondition(unit)), heldPath("blog")) {
			t.Errorf("a restart of the server starts %s", unit)
		}
	}
	before := s.starts()
	h := New(io.Discard)
	w := s.watchSites()
	s.deploy("blog", "api", "run", programBody)
	w.lookedAt("blog")
	if err := h.EnvApply("blog", Scope{Kind: "app"}, map[string]string{"A": "b"}, nil, true); err != nil {
		t.Errorf("a setting can be saved: %v", err)
	}
	if err := h.Sync("blog"); err != nil {
		t.Error(err)
	}
	for what, err := range map[string]error{
		"start":              h.SiteOp("blog", "web", "start"),
		"run the job now":    h.SiteOp("blog", "tidy", "restart"),
		"a restore":          h.BackupRestoreApp("blog", "latest"),
		"unbind":             h.Unbind("blog", "postgres"),
		"bind":               h.Bind("blog", "postgres", newData, nil),
		"delete":             h.Delete("blog", "blog"),
		"another move":       StartMigrate("blog", "postgres", "pg-17"),
		"delete the old one": h.Delete("pg-16", "pg-16"),
		"delete the new one": h.Delete("pg-17", "pg-17"),
		"move the new one":   h.canLeave("pg-17"),
	} {
		if err == nil || !strings.Contains(err.Error(), "moving") {
			t.Errorf("%s: %v", what, err)
		}
	}
	s.isFromTheStore()
	if err := beginUpdate("blog", pendingUpdate{To: "2.0.0"}); err == nil || !strings.Contains(err.Error(), "being moved") {
		t.Errorf("an update began: %v", err)
	}
	if s.starts() != before {
		t.Errorf("started:\n%s", s.read(s.systemdLog))
	}
	letGo()
	if move := s.ended(); move.Error != "" {
		t.Error(move.Error)
	}
	s.waitLive("api") // what arrived meanwhile
	s.wantRunning()
}

// G11: the helper stops in each state. The next one ends the move, and blog runs on whole data.
func TestDataMoveAfterARestart(t *testing.T) {
	for state, want := range map[migrationState]string{dataCopying: oldData, dataSwitching: newData, dataSettling: newData, dataUndoing: oldData} {
		t.Run(string(state), func(t *testing.T) {
			s := newDataServer(t)
			old := readBindings()[0]
			new := Binding{App: "blog", Interface: "postgres", Provider: newData, Token: "t", Values: map[string]string{"DATABASE_URL": "postgres://pg-17"}}
			h := New(io.Discard)
			if err := h.stopAndHold("blog"); err != nil {
				t.Fatal(err)
			}
			if state == dataSettling || state == dataUndoing { // undoing after the binding changed and the env didn't
				writeBindings([]Binding{new})
			}
			if state == dataSettling {
				writeConsumerEnv("blog")
			}
			saveMigration(Migration{App: "blog", Interface: "postgres", From: oldData, To: newData, Started: time.Now(), State: state, Old: &old, New: &new})
			recoverMigrations()
			move := s.ended()
			if s.uses() != want || (move.Error == "") != (want == newData) {
				t.Errorf("uses %s: %+v", s.uses(), move)
			}
			s.wantRunning()
			if err := StartMigrate("blog", "postgres", map[string]string{oldData: "pg-17", newData: "pg-16"}[want]); err != nil {
				t.Errorf("it can't be moved again: %v", err)
			}
			s.ended()
		})
	}
}

// A move that the update from an older nook ended part way: that record has no state.
func TestDataMoveFromAnOlderNook(t *testing.T) {
	s := newDataServer(t)
	os.MkdirAll(migrationsDir(), 0o755)
	s.testServer.write(migrationPath("blog"), `{"app":"blog","interface":"postgres","from":"`+oldData+`","to":"`+newData+`","started":"2026-12-31T10:00:00Z"}`)
	recoverMigrations()
	if move := s.ended(); move.Error == "" || s.uses() != oldData {
		t.Errorf("%+v", move)
	}
	s.wantRunning()
}

func TestDataMoveCalledOff(t *testing.T) {
	s := newDataServer(t)
	started, _ := s.holdCopy()
	if err := StartMigrate("blog", "postgres", "pg-17"); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := CallOffMigrate("blog"); err != nil {
		t.Fatal(err)
	}
	if move := s.ended(); move.Error != "you called it off" || s.uses() != oldData {
		t.Errorf("%+v", move)
	}
	s.wantRunning()
	if hooks := s.hooks.all(); hooks[len(hooks)-1] != "./deprovision.sh pg-17" {
		t.Errorf("the new one still has it: %v", hooks)
	}
	if err := CallOffMigrate("blog"); err == nil {
		t.Error("called off a move that's over")
	}
}

func TestDataMoveFails(t *testing.T) {
	for name, fail := range map[string]func(s *dataServer) (undo func()){
		"the copy": func(s *dataServer) func() {
			s.copy = func(context.Context) error { return errors.New("pg_dump: lost connection") }
			return func() {}
		},
		"a unit that can't be stopped": func(s *dataServer) func() {
			stub := s.read(filepath.Join(s.testServer.dir, "systemctl"))
			s.script("systemctl", `[ "$1" = stop ] && exit 1`+"\n"+stub)
			return func() { os.WriteFile(filepath.Join(s.testServer.dir, "systemctl"), []byte(stub), 0o755) }
		},
		"the app's new settings": func(s *dataServer) func() { // a folder is in the way of the file
			s.copy = func(context.Context) error {
				os.Rename(servicesEnvPath("blog"), servicesEnvPath("blog")+".kept")
				return os.MkdirAll(filepath.Join(servicesEnvPath("blog"), "in-the-way"), 0o755)
			}
			return func() {}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newDataServer(t)
			undo := fail(s)
			if err := StartMigrate("blog", "postgres", "pg-17"); err != nil {
				t.Fatal(err)
			}
			if name == "the app's new settings" { // it can't go back either until someone clears the way
				s.waitUntil("it says what's wrong", func() bool { move, _ := readMigration("blog"); return move.Problem != "" && appMovesRest() })
				if move, _ := readMigration("blog"); move.State != dataUndoing || s.appsRun() {
					t.Errorf("%+v", move)
				}
				os.RemoveAll(servicesEnvPath("blog"))
				os.Rename(servicesEnvPath("blog")+".kept", servicesEnvPath("blog"))
				if err := CallOffMigrate("blog"); err != nil { // Try again
					t.Fatal(err)
				}
			}
			if move := s.ended(); move.Error == "" || s.uses() != oldData {
				t.Errorf("%+v", move)
			}
			undo()
			if name != "a unit that can't be stopped" {
				s.wantRunning()
			}
		})
	}
}

func TestDataMoveIsRefusedBeforeAnythingStops(t *testing.T) {
	for why, set := range map[string]func(s *dataServer){
		"being backed up":      func(s *dataServer) { freezeApp("blog") },
		"moving to another on": func(s *dataServer) { s.hold(moveStopped) },
		"is moving to admin.b": func(s *dataServer) {
			saveAppMove(appMoveRecord{ID: "one", App: "blog", State: appStopped, Other: "admin.beta.example"})
		},
		"pg-17 is moving": func(s *dataServer) {
			saveAppMove(appMoveRecord{ID: "one", App: "pg-17", State: appStopped, Other: "admin.beta.example"})
		},
	} {
		s := newDataServer(t)
		set(s)
		if err := StartMigrate("blog", "postgres", "pg-17"); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", why, err)
		}
		if s.calls("stop "+blogUnit) > 0 {
			t.Errorf("%s: stopped it", why)
		}
	}
}

func TestNothingConnectsToAnAppThatLeaves(t *testing.T) {
	s := newDataServer(t)
	saveAppMove(appMoveRecord{ID: "one", App: "pg-17", State: appStopped, Other: "admin.beta.example"})
	if err := New(io.Discard).Bind("blog", "postgres", newData, nil); err == nil || !strings.Contains(err.Error(), "pg-17 is moving") || s.uses() != oldData {
		t.Errorf("connected blog to it: %v", err)
	}
}

func TestPasswordsOfAMoveAreOnlyRoots(t *testing.T) {
	s := newDataServer(t)
	started, letGo := s.holdCopy()
	if err := StartMigrate("blog", "postgres", "pg-17"); err != nil {
		t.Fatal(err)
	}
	<-started
	if info, err := os.Stat(migrationPath("blog")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info, err)
	}
	for _, move := range Migrations() {
		if move.Old != nil || move.New != nil {
			t.Error("the dashboard gets them")
		}
	}
	letGo()
	s.ended()
	if strings.Contains(s.read(filepath.Join(config.LibDir, "migrations", "blog.json")), "postgres://") {
		t.Error("they're still there after the move")
	}
}
