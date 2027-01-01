package core

// Moving one app to a linked server (#111, step C), on the two servers it moves between. Both back up to the same
// repository, so the app's folder goes across as a snapshot, and its settings (limits, env, grants, login and ports
// switches, store entry) as a small bundle over the link. appmove_job.go takes the move from step to step.
//
// Each server keeps where it is in the move in a record of its own, and appMoveTable is the only thing that changes
// it. A step says what's wanted, does or joins the work for it and answers with the state, so it can be asked again
// after a lost answer, a restart or a dropped link. The app can't run on both servers or be lost, because:
//
//   - the old server gives up the app (moved) before the new one starts it, and from then on starts it again only when
//     the new one has said it never will, or when a person says so
//   - the old server deletes its copy only after the new one has said that the app runs there
//
// An app that uses or provides a service (a database) doesn't move this way: its provider is on this server.

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/grants"
	"github.com/sparkstonepdx/nook/internal/names"
	"github.com/sparkstonepdx/nook/internal/publishing"
)

type appMoveState string

const (
	appNotMoving appMoveState = ""

	// on the server it leaves
	appStopping  appMoveState = "stopping"  // stopping it and backing it up
	appStopped   appMoveState = "stopped"   // backed up, and the new server may restore it but not start it
	appMovedAway appMoveState = "moved"     // the new server may start it
	appRemoving  appMoveState = "removing"  // it runs on the new server: deleting this copy
	appGone      appMoveState = "gone"      // over: this copy is deleted
	appReturning appMoveState = "returning" // called off: starting it here again
	appStayed    appMoveState = "stayed"    // over: it runs here

	// on the server it moves to
	appRestoring  appMoveState = "restoring"  // its folder and settings are on their way
	appReady      appMoveState = "ready"      // all here, and not started
	appStarting   appMoveState = "starting"   // the old server gave it up: starting it and checking that it works
	appArrived    appMoveState = "arrived"    // over: it runs here
	appHalting    appMoveState = "halting"    // called off after it started: stopping it
	appDiscarding appMoveState = "discarding" // called off, and it never runs here again: deleting this copy
	appAbandoned  appMoveState = "abandoned"  // over: this copy is deleted

	appMoveUnknown appMoveState = "unknown" // the record can't be read
)

type appMoveEventName string

const (
	leaveAsked      appMoveEventName = "leave"
	appBackedUp     appMoveEventName = "backed up"
	appNotBackedUp  appMoveEventName = "couldn't be backed up"
	releaseAsked    appMoveEventName = "release"
	backAsked       appMoveEventName = "back" // the new server never runs it
	finishAsked     appMoveEventName = "finish"
	appRemoved      appMoveEventName = "removed"
	appReturned     appMoveEventName = "returned"
	arriveAsked     appMoveEventName = "arrive"
	appRestored     appMoveEventName = "restored"
	appNotRestored  appMoveEventName = "couldn't be restored"
	appStartAsked   appMoveEventName = "start"
	appWorks        appMoveEventName = "works"
	appDoesNotWork  appMoveEventName = "doesn't work"
	abandonAsked    appMoveEventName = "abandon"
	appHalted       appMoveEventName = "stopped"
	appDiscarded    appMoveEventName = "discarded"
	startByHand     appMoveEventName = "start here, by hand"
	startByHandSure appMoveEventName = "start here, by hand, and it doesn't run on the other server"
	removeByHand    appMoveEventName = "remove here, by hand, and the other server has it"
)

// appMoveTable is every state and what each event makes of it. An event that isn't there is refused. The states that
// are over have no rows for a new move: afterAppMoveEvent starts those from appNotMoving.
var appMoveTable = map[appMoveState]map[appMoveEventName]appMoveState{
	appNotMoving: {leaveAsked: appStopping, backAsked: appStayed, arriveAsked: appRestoring, abandonAsked: appAbandoned},
	appStopping: {leaveAsked: appStopping, appBackedUp: appStopped, appNotBackedUp: appReturning, backAsked: appReturning,
		startByHand: appReturning, startByHandSure: appReturning},
	appStopped: {leaveAsked: appStopped, releaseAsked: appMovedAway, backAsked: appReturning, startByHand: appReturning,
		startByHandSure: appReturning},
	appMovedAway: {leaveAsked: appMovedAway, releaseAsked: appMovedAway, finishAsked: appRemoving, backAsked: appReturning,
		startByHandSure: appReturning, removeByHand: appRemoving},
	appRemoving:  {releaseAsked: appRemoving, finishAsked: appRemoving, removeByHand: appRemoving, appRemoved: appGone},
	appGone:      {finishAsked: appGone},
	appReturning: {backAsked: appReturning, startByHand: appReturning, startByHandSure: appReturning, appReturned: appStayed},
	appStayed:    {backAsked: appStayed},

	appRestoring: {arriveAsked: appRestoring, appRestored: appReady, appNotRestored: appDiscarding, abandonAsked: appDiscarding,
		removeByHand: appDiscarding},
	appReady: {arriveAsked: appReady, appStartAsked: appStarting, startByHandSure: appStarting, abandonAsked: appDiscarding,
		removeByHand: appDiscarding},
	appStarting: {arriveAsked: appStarting, appStartAsked: appStarting, appWorks: appArrived, appDoesNotWork: appHalting,
		abandonAsked: appHalting},
	appHalting:    {abandonAsked: appHalting, removeByHand: appHalting, appHalted: appDiscarding},
	appArrived:    {arriveAsked: appArrived, appStartAsked: appArrived},
	appDiscarding: {abandonAsked: appDiscarding, removeByHand: appDiscarding, appDiscarded: appAbandoned},
	appAbandoned:  {abandonAsked: appAbandoned},

	appMoveUnknown: {startByHandSure: appReturning},
}

func (s appMoveState) over() bool {
	return slices.Contains([]appMoveState{appNotMoving, appGone, appStayed, appArrived, appAbandoned}, s)
}

func (s appMoveState) active() bool { return !s.over() }

// holds says that the app has to stay stopped here.
func (s appMoveState) holds() bool { return s.active() && s != appReturning && s != appStarting }

// settlesSoon says that this server is working on it, so the state is about to change by itself. A copy that's being
// discarded isn't worth waiting for: it's certain by then that it never runs.
func (s appMoveState) settlesSoon() bool {
	return slices.Contains([]appMoveState{appStopping, appRemoving, appReturning, appRestoring, appStarting, appHalting}, s)
}

// appMoveRecord is one server's side of an app's move. The last one stays after the move is over, so a late step of
// it isn't taken for a new move.
type appMoveRecord struct {
	ID       string       `json:"id"`
	App      string       `json:"app"`
	State    appMoveState `json:"state"`
	Other    string       `json:"other"`              // the other server's address, for people
	Snapshot string       `json:"snapshot,omitempty"` // on the old server
	Sites    []string     `json:"sites,omitempty"`    // the ones that worked before the move
	ByHand   bool         `json:"byHand,omitempty"`   // a person started it here: then there's no other copy to go back to
	Why      string       `json:"why,omitempty"`      // why it was called off, or what doesn't work though it runs here
	Problem  string       `json:"problem,omitempty"`  // what stops the work of this state for now
	TokenID  string       `json:"tokenId,omitempty"`  // the deploy token made for it here
}

type appMoveEvent struct {
	name     appMoveEventName
	id       string // empty from a person, who means whichever move is going
	why      string // with what ends the move, or what doesn't work though it runs here
	snapshot string // with appBackedUp
}

var errOtherMayRunApp = errors.New("the other server may be running it, and two copies would each get different data. " +
	"Make sure that it doesn't run there first")

// afterAppMoveEvent is where event takes a record, or why it can't.
func (r appMoveRecord) afterAppMoveEvent(event appMoveEvent) (appMoveRecord, error) {
	if event.id != "" && event.id != r.ID {
		if r.State.active() {
			return r, errors.New(r.whyHeld())
		}
		r = appMoveRecord{ID: event.id, App: r.App}
	}
	next, ok := appMoveTable[r.State][event.name]
	switch {
	case ok && r.State == appStarting && event.name == appDoesNotWork && r.ByHand:
		next = appArrived
	case !ok && r.State == appMovedAway && event.name == startByHand, !ok && r.State == appReady && event.name == startByHand,
		!ok && r.State == appMoveUnknown:
		return r, errOtherMayRunApp
	case !ok:
		return r, errors.New(r.whyNot())
	}
	if event.name == startByHandSure && r.State == appReady {
		r.ByHand = true
	}
	if next != r.State {
		r.Problem = ""
	}
	r.State, r.Why, r.Snapshot = next, cmp.Or(event.why, r.Why), cmp.Or(event.snapshot, r.Snapshot)
	return r, nil
}

func (r appMoveRecord) whyHeld() string {
	switch r.State {
	case appMoveUnknown:
		return fmt.Sprintf("nook can't read its note about moving %s, so it can't tell whether it runs on another server", r.App)
	case appStopping, appStopped:
		return fmt.Sprintf("%s is moving to %s", r.App, r.Other)
	case appMovedAway, appRemoving:
		return fmt.Sprintf("%s moved to %s, and this copy of it is stopped", r.App, r.Other)
	case appReturning:
		return fmt.Sprintf("%s's move was called off, and it's starting here again", r.App)
	case appHalting, appDiscarding:
		return fmt.Sprintf("%s's move here was called off, and nook is deleting this copy", r.App)
	}
	return fmt.Sprintf("%s is moving here from %s", r.App, r.Other)
}

// whyNot says why a step of the move that r is about can't be done.
func (r appMoveRecord) whyNot() string {
	switch r.State {
	case appStayed, appAbandoned, appHalting, appDiscarding, appReturning:
		return cmp.Or(r.Why, "this move was called off")
	case appArrived:
		return r.App + " runs here"
	case appGone, appRemoving:
		return r.App + " runs on " + r.Other + ", and this copy of it is deleted"
	case appNotMoving:
		return "this server isn't moving " + r.App
	}
	return r.whyHeld()
}

// ---- the record on disk ----

var appMovesDir = func() string { return filepath.Join(filepath.Dir(config.StateDir), "app-moves") }

func appMovePath(app string) string { return filepath.Join(appMovesDir(), app+".json") }

func recordedApps(dir string) []string {
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var apps []string
	for _, file := range files {
		apps = append(apps, strings.TrimSuffix(filepath.Base(file), ".json"))
	}
	return apps
}

func readAppMove(app string) appMoveRecord {
	body, err := os.ReadFile(appMovePath(app))
	if errors.Is(err, os.ErrNotExist) {
		return appMoveRecord{App: app}
	}
	var record appMoveRecord
	if err != nil || json.Unmarshal(body, &record) != nil || appMoveTable[record.State] == nil {
		return appMoveRecord{App: app, State: appMoveUnknown}
	}
	return record
}

var writeAppMove = writeToDisk // a var for tests

func saveAppMove(record appMoveRecord) error {
	os.MkdirAll(appMovesDir(), 0o700)
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return writeAppMove(appMovePath(record.App), append(body, '\n'))
}

var appMoveMu sync.Mutex // one change of a record at a time; only the helper changes them

// errAppMoveNotSaved: the record is as it was, because it couldn't be written (a full disk, say). It isn't this server's
// answer to the step, so the step has to be asked again.
var errAppMoveNotSaved = errors.New("couldn't save where the move is")

// moveAppBy moves app's record by event. change, when given, adds to the new record.
func moveAppBy(app string, event appMoveEvent, change func(*appMoveRecord)) (appMoveRecord, error) {
	appMoveMu.Lock()
	defer appMoveMu.Unlock()
	before := readAppMove(app)
	after, err := before.afterAppMoveEvent(event)
	if err != nil {
		return before, err
	}
	if change != nil {
		change(&after)
	}
	if err := saveAppMove(after); err != nil {
		return before, fmt.Errorf("%w: %v", errAppMoveNotSaved, err)
	}
	tellMoveNews()
	return after, nil
}

// appMoveStuck notes what stops the work of a state, which is tried again when it's next asked for.
func appMoveStuck(record appMoveRecord, problem error) {
	log.Printf("moving %s: %v", record.App, problem)
	appMoveMu.Lock()
	defer appMoveMu.Unlock()
	now := readAppMove(record.App)
	if now.ID != record.ID || now.State != record.State {
		return
	}
	now.Problem = problem.Error()
	saveAppMove(now)
	tellMoveNews()
}

// ---- the steps ----

// AppMoveAsk is one step of a move, as the server that runs the move asks for it.
type AppMoveAsk struct {
	App, ID, Step string
	Other         string // the other server's address
	Repo          string // for a check: the backup repository of the old server
	By            string
	Bundle        *AppBundle
}

// AppMoveAnswer is where this server is after a step.
type AppMoveAnswer struct {
	ID      string       `json:"id"`
	State   appMoveState `json:"state"`
	Refused string       `json:"refused,omitempty"` // why the step can't be done, now or later
	Why     string       `json:"why,omitempty"`
	Problem string       `json:"problem,omitempty"`
	Repo    string       `json:"repo,omitempty"`
	Bundle  *AppBundle   `json:"bundle,omitempty"`
	Token   string       `json:"token,omitempty"`
}

const (
	stepCanLeave  = "can leave"
	stepCanArrive = "can arrive"
	stepToken     = "token"
)

// appMoveAnswerWithin is how long a step waits for its work before it answers that it isn't done yet.
var appMoveAnswerWithin = time.Minute

// AppMoveStep does one step of app's move here, or joins the work that's going, and answers with where that is.
func (h *Host) AppMoveStep(ask AppMoveAsk) AppMoveAnswer {
	refused := func(err error) AppMoveAnswer {
		record := readAppMove(ask.App)
		return AppMoveAnswer{ID: record.ID, State: record.State, Why: record.Why, Refused: err.Error()}
	}
	if !names.App(ask.App) {
		return AppMoveAnswer{Refused: "that isn't an app name"}
	}
	var err error
	switch ask.Step {
	case stepCanLeave:
		if err = h.canLeave(ask.App); err == nil {
			return AppMoveAnswer{Repo: LoadBackupConfig().Repo}
		}
	case stepCanArrive:
		if err = h.canArrive(ask.App, ask.Repo); err == nil {
			return AppMoveAnswer{}
		}
	case stepToken:
		return h.appMoveToken(ask, refused)
	case string(leaveAsked):
		err = h.leave(ask)
	case string(arriveAsked):
		err = h.arrive(ask)
	case string(releaseAsked), string(backAsked), string(finishAsked), string(appStartAsked), string(abandonAsked):
		_, err = moveAppBy(ask.App, appMoveEvent{name: appMoveEventName(ask.Step), id: ask.ID}, func(record *appMoveRecord) { record.Other = cmp.Or(record.Other, ask.Other) })
	default:
		err = fmt.Errorf("a move has no step %q", ask.Step)
	}
	if errors.Is(err, errAppMoveNotSaved) {
		record := readAppMove(ask.App)
		return AppMoveAnswer{ID: record.ID, State: record.State, Problem: err.Error()}
	}
	if err != nil {
		return refused(err)
	}
	record := h.settle(ask.App)
	answer := AppMoveAnswer{ID: record.ID, State: record.State, Why: record.Why, Problem: record.Problem}
	if ask.Step == string(leaveAsked) && (record.State == appStopped || record.State == appMovedAway) {
		bundle, err := appBundle(record)
		if err != nil {
			answer.Problem = err.Error()
		}
		answer.Bundle = &bundle
	}
	return answer
}

// settle has the work of app's state done, and waits for it until appMoveAnswerWithin.
func (h *Host) settle(app string) appMoveRecord {
	enough := time.NewTimer(appMoveAnswerWithin)
	defer enough.Stop()
	news := nextMoveNews()
	workOnAppMove(app)
	for {
		record := readAppMove(app)
		if !record.State.settlesSoon() || record.Problem != "" {
			return record
		}
		select {
		case <-news:
			news = nextMoveNews()
		case <-enough.C:
			return record
		}
	}
}

func appUsesServices(app string) error {
	for _, b := range readBindings() {
		papp, _ := splitAppProvider(b.Provider)
		if b.App == app {
			return fmt.Errorf("%s uses %s from %s: unbind it first (Services page), since that stays on this server", app, b.Interface, b.Provider)
		}
		if papp == app {
			return fmt.Errorf("%s provides %s to %s: move or unbind that first", app, b.Interface, b.App)
		}
	}
	return providesToAMove(app)
}

// canLeave says why app can't move away now. Nothing has stopped by then.
func (h *Host) canLeave(app string) error {
	if !LoadBackupConfig().Configured() {
		return errors.New("this server has no backups set up: an app moves through them")
	}
	if _, err := LookupApp(app); err != nil {
		return err
	}
	if err := appIsFree(app); err != nil {
		return err
	}
	if backupLocked() {
		return errBackupsBusy
	}
	return EnsureRestic(h.Out)
}

// appIsFree says why nothing can begin with app that stops it: something else is working on it.
func appIsFree(app string) error {
	if err := AppsHeld(); err != nil {
		return err
	}
	if err := appUsesServices(app); err != nil {
		return err
	}
	if err := notInAnyMove(app); err != nil {
		return err
	}
	if isPaused(app) || isUnwatched(app) {
		return fmt.Errorf("%s is being backed up or restored: try again when that's done", app)
	}
	return noPendingUpdate(app)
}

func (h *Host) leave(ask AppMoveAsk) error {
	event := appMoveEvent{name: leaveAsked, id: ask.ID}
	if readAppMove(ask.App).ID == ask.ID {
		_, err := moveAppBy(ask.App, event, nil)
		return err
	}
	if err := h.canLeave(ask.App); err != nil {
		return err
	}
	sites := workingSites(ask.App)
	return betweenSteps(func() error { // a sync or an update step that's going finishes first, and none begins after
		if err := appIsFree(ask.App); err != nil {
			return err
		}
		_, err := moveAppBy(ask.App, event, func(record *appMoveRecord) { record.Other, record.Sites = ask.Other, sites })
		return err
	})
}

// workingSites are the sites that have to work on the new server too.
func workingSites(app string) []string {
	published, _ := publishing.Read(app)
	running := RunningSites(app)
	var sites []string
	for _, site := range SiteNames(app) {
		if published.Sites[site].State != publishing.Live {
			continue
		}
		if slices.Contains(running, site) {
			if state := UnitProps(UnitName(app, site), "ActiveState")["ActiveState"]; state == "failed" || state == "inactive" {
				continue
			}
		}
		sites = append(sites, site)
	}
	return sites
}

// canArrive says why app can't move here now.
func (h *Host) canArrive(app, repo string) error {
	c := LoadBackupConfig()
	switch {
	case !c.Configured():
		return errors.New("this server has no backups set up: an app moves through them (the same repository as the other server's)")
	case h.S.BaseDomain == config.PlaceholderDomain:
		return errors.New("this server has no default domain yet, and an app's usual addresses are under it. Set one on the Domains page first")
	case repo != c.Repo:
		return fmt.Errorf("the servers back up to different places (%s there, %s here): an app moves through a repository both use", repo, c.Repo)
	}
	if err := appNameFree(app); err != nil {
		return err
	}
	return EnsureRestic(h.Out)
}

func appNameFree(app string) error {
	if err := AppsHeld(); err != nil {
		return err
	}
	if _, err := LookupApp(app); err == nil {
		return fmt.Errorf("this server already has an app called %s", app)
	}
	return checkNameFree(app)
}

// arrivingBundles holds what an arriving app brings, only in memory: it has the app's passwords in it. After a restart
// the restore goes on when the step is asked for again, which brings the bundle again.
var arrivingBundles sync.Map

func (h *Host) arrive(ask AppMoveAsk) error {
	event := appMoveEvent{name: arriveAsked, id: ask.ID}
	if ask.Bundle == nil || ask.Bundle.App != ask.App {
		return errors.New("that step has to bring the app's settings")
	}
	if readAppMove(ask.App).ID == ask.ID {
		arrivingBundles.Store(ask.ID, *ask.Bundle)
		_, err := moveAppBy(ask.App, event, nil)
		return err
	}
	if err := h.canArrive(ask.App, ask.Bundle.Repo); err != nil {
		return err
	}
	if err := ask.Bundle.check(); err != nil {
		return err
	}
	unlock, err := Lock() // no app with this name can be made in between
	if err != nil {
		return err
	}
	defer unlock()
	if err := appNameFree(ask.App); err != nil {
		return err
	}
	arrivingBundles.Store(ask.ID, *ask.Bundle)
	_, err = moveAppBy(ask.App, event, func(record *appMoveRecord) { record.Other, record.Sites = ask.Other, ask.Bundle.Sites })
	return err
}

const movedTokenLabel = "moved here"

// appMoveToken makes the deploy token of an app that arrived. Asked again, because the answer was lost, it makes
// another one and drops the first.
func (h *Host) appMoveToken(ask AppMoveAsk, refused func(error) AppMoveAnswer) AppMoveAnswer {
	record := readAppMove(ask.App)
	if record.ID != ask.ID || record.State != appArrived {
		return refused(errors.New(record.whyNot()))
	}
	if record.TokenID != "" {
		TokenRevoke(ask.App, record.TokenID)
	}
	secret, info, err := TokenCreate(ask.App, movedTokenLabel, ask.By)
	if err != nil {
		return refused(err)
	}
	record.TokenID = info.ID
	appMoveMu.Lock()
	defer appMoveMu.Unlock()
	if err := saveAppMove(record); err != nil {
		return refused(err)
	}
	return AppMoveAnswer{ID: record.ID, State: record.State, Token: secret}
}

// AppMoveByHand is for when the server that runs the move can't finish it: start the app here, or remove this copy.
// Where the other server may have the app running, or may be the only one without a copy, it wants to hear that a
// person made sure.
func (h *Host) AppMoveByHand(app, do string, sure bool) error {
	record := readAppMove(app)
	if !record.State.active() {
		return fmt.Errorf("%s isn't moving", app)
	}
	event := appMoveEvent{}
	if record.State != appReady || do == "remove" {
		event.why = "a person called this move off"
	}
	switch {
	case do == "start" && sure:
		event.name = startByHandSure
	case do == "start":
		event.name = startByHand
	case do == "remove" && sure:
		event.name = removeByHand
	case do == "remove":
		return errors.New("this deletes the copy on this server. Make sure that the other server has it first")
	default:
		return fmt.Errorf("start or remove, not %q", do)
	}
	if _, err := moveAppBy(app, event, nil); err != nil {
		return err
	}
	after := h.settle(app)
	if after.Problem != "" {
		return errors.New(after.Problem)
	}
	switch after.State {
	case appStayed, appArrived:
		h.say("%s runs here", app)
	case appGone, appAbandoned:
		h.say("deleted this copy of %s", app)
	default:
		h.say("nook is still working on it")
	}
	return nil
}

// ---- the work of each state ----

// The work of a state is done by one goroutine for each app. Starting the app again has one of its own: a backup that
// was called off can take long to end, and the app doesn't wait for it.
var (
	appMoveTurns   = appTurns{turns: map[string]syncTurn{}}
	appReturnTurns = appTurns{turns: map[string]syncTurn{}}
)

func init() {
	appMoveTurns.run = func(app string) {
		for newMoveHost().advanceAppMove(app, func(state appMoveState) bool { return state != appReturning }) {
		}
	}
	appReturnTurns.run = func(app string) {
		newMoveHost().advanceAppMove(app, func(state appMoveState) bool { return state == appReturning })
	}
}

func newMoveHost() *Host { return New(log.Writer()) }

func workOnAppMove(app string) {
	switch readAppMove(app).State {
	case appReturning:
		appReturnTurns.changed(app)
	case appStopping, appRemoving, appRestoring, appStarting, appHalting, appDiscarding:
		appMoveTurns.changed(app)
	}
}

// recoverAppMoves goes on, as the helper starts, with what the last one was doing.
func recoverAppMoves() {
	for _, app := range recordedApps(appMovesDir()) {
		workOnAppMove(app)
	}
	for _, job := range AppMoveJobs() {
		runAppMove(job.ID)
	}
}

// advanceAppMove does the work of app's state and moves it on. False when there's nothing to do, or it couldn't be done.
func (h *Host) advanceAppMove(app string, mine func(appMoveState) bool) bool {
	record := readAppMove(app)
	if !mine(record.State) {
		return false
	}
	event, worked, err := h.appMoveWork(record)
	if err != nil {
		appMoveStuck(record, err)
		return false
	}
	if !worked {
		return false
	}
	event.id = record.ID
	if _, err := moveAppBy(app, event, nil); err != nil {
		h.say("moving %s: %v", app, err) // it was called off meanwhile: the new state has work of its own
	}
	workOnAppMove(app)
	return true
}

func (h *Host) appMoveWork(record appMoveRecord) (event appMoveEvent, worked bool, err error) {
	app := record.App
	switch record.State {
	case appStopping:
		snapshot, err := h.stopAndBackUp(app)
		if err != nil {
			return appMoveEvent{name: appNotBackedUp, why: fmt.Sprintf("backing up %s failed: %v", app, err)}, true, nil
		}
		return appMoveEvent{name: appBackedUp, snapshot: snapshot}, true, nil
	case appReturning:
		return appMoveEvent{name: appReturned}, true, h.startHeld(app)
	case appRemoving:
		units := appUnits(app)
		if err := h.deleteWhatIsLeft(app); err != nil {
			return event, false, err
		}
		return appMoveEvent{name: appRemoved}, true, dropHold(app, units)
	case appRestoring:
		bundle, here := arrivingBundles.Load(record.ID)
		if !here {
			return event, false, nil
		}
		if err := h.restoreArriving(bundle.(AppBundle)); err != nil {
			return appMoveEvent{name: appNotRestored, why: fmt.Sprintf("restoring %s failed: %v", app, err)}, true, nil
		}
		arrivingBundles.Delete(record.ID)
		return appMoveEvent{name: appRestored}, true, nil
	case appStarting:
		if err := AppsHeld(); err != nil {
			return event, false, err
		}
		refused, err := h.startArrived(record)
		if err != nil {
			return appMoveEvent{name: appDoesNotWork, why: fmt.Sprintf("%s didn't work on the new server: %v", app, err)}, true, nil
		}
		return appMoveEvent{name: appWorks, why: refused}, true, nil
	case appHalting:
		return appMoveEvent{name: appHalted}, true, h.stopAndHold(app)
	case appDiscarding:
		arrivingBundles.Delete(record.ID)
		units := appUnits(app)
		if err := h.deleteWhatIsLeft(app); err != nil {
			return event, false, err
		}
		return appMoveEvent{name: appDiscarded}, true, dropHold(app, units)
	}
	return event, false, nil
}

func (h *Host) stopAndBackUp(app string) (snapshot string, err error) {
	h.say("%s: stopping it to move it", app)
	if err := h.stopAndHold(app); err != nil {
		return "", err
	}
	backup, err := h.backupOne(LoadBackupConfig(), app)
	if err != nil {
		return "", err
	}
	if backup.Error != "" { // some files couldn't be read, and the copy they're in is about to be deleted
		return "", errors.New(backup.Error)
	}
	h.say("%s: backed up as %s", app, backup.Snapshot)
	return backup.Snapshot, nil
}

// backupOne backs up app alone, under the same lock as the daily run.
func (h *Host) backupOne(c BackupConfig, app string) (AppBackup, error) {
	lock, err := lockBackups()
	if err != nil {
		return AppBackup{}, err
	}
	defer lock.Close()
	if err := AppsHeld(); err != nil {
		return AppBackup{}, err
	}
	if err := EnsureRestic(h.Out); err != nil {
		return AppBackup{}, err
	}
	freezing, err := h.beginFreezing()
	if err != nil {
		return AppBackup{}, err
	}
	defer freezing.Close()
	writeUsers()
	r := h.backupApp(c, app)
	if r.Snapshot == "" {
		return r, errors.New(r.Error)
	}
	return r, nil
}

func (h *Host) deleteWhatIsLeft(app string) error {
	stages, _ := filepath.Glob(filepath.Join(restoreRoot+config.AppsDir, ".restore", app+"-*"))
	for _, stage := range stages {
		if regexp.MustCompile(`^` + regexp.QuoteMeta(app) + `-\d+$`).MatchString(filepath.Base(stage)) {
			os.RemoveAll(stage)
		}
	}
	if _, err := LookupApp(app); err != nil && !appLeftovers(app) {
		return nil
	}
	return h.deleteApp(app)
}

// startArrived starts an app that was restored here and checks each site that worked before the move. refused says
// which addresses it may not use here, which a person has to allow: the rest of the app works.
func (h *Host) startArrived(record appMoveRecord) (refused string, err error) {
	if err := h.Sync(record.App); err != nil {
		return "", err
	}
	published, _ := publishing.Read(record.App)
	var notAllowed []string
	for _, site := range record.Sites {
		switch status := published.Sites[site]; status.State {
		case publishing.Live:
		case publishing.Refused:
			notAllowed = append(notAllowed, status.Reason())
			continue
		default:
			return "", fmt.Errorf("%s isn't live: %s", site, status.Reason())
		}
		if !slices.Contains(RunningSites(record.App), site) {
			continue
		}
		kind := "web"
		if published.Sites[site].Host == "" {
			kind = "service"
		}
		if err := updateWorks(record.App, site, CatalogApp{Kind: kind, Health: SiteHealthPath(record.App, site)}); err != nil {
			return "", err
		}
	}
	if len(notAllowed) > 0 && len(notAllowed) == len(record.Sites) {
		return "", errors.New("none of its sites can be here: " + strings.Join(notAllowed, ". "))
	}
	return strings.Join(notAllowed, ". "), nil
}

// ---- what goes across ----

// AppBundle is an app's settings, moving to another server.
type AppBundle struct {
	App      string            `json:"app"`
	From     string            `json:"from"` // the old server's id: the snapshot's restic host
	Repo     string            `json:"repo"` // the backup repository, which must be the new server's too
	Snapshot string            `json:"snapshot"`
	UID      int               `json:"uid"`
	GID      int               `json:"gid"`
	Files    map[string]string `json:"files"` // absolute path: base64 contents (all root-owned, 0600 or 0644)
	Modes    map[string]uint32 `json:"modes"`
	Grants   []grants.Grant    `json:"grants"`
	Domain   string            `json:"domain"` // the old server's default domain
	Sites    []string          `json:"sites"`  // the ones that worked on the old server
	Store    *Installed        `json:"store,omitempty"`
	GitHub   string            `json:"github,omitempty"` // the repo that deploys it
}

// appBundle is built each time it's asked for: nothing can change these settings while the app moves.
func appBundle(record appMoveRecord) (AppBundle, error) {
	app := record.App
	u, err := LookupApp(app)
	if err != nil {
		return AppBundle{}, err
	}
	c := LoadBackupConfig()
	bundle := AppBundle{App: app, From: c.ServerID, Repo: c.Repo, Snapshot: record.Snapshot, UID: u.UID, GID: u.GID, Files: map[string]string{},
		Modes: map[string]uint32{}, Sites: record.Sites, GitHub: AppRepo(app)}
	for _, path := range appFiles(app) {
		content, err := os.ReadFile(path)
		if err != nil {
			return AppBundle{}, err
		}
		info, err := os.Stat(path)
		if err != nil {
			return AppBundle{}, err
		}
		bundle.Files[path] = base64.StdEncoding.EncodeToString(content)
		bundle.Modes[path] = uint32(info.Mode().Perm())
	}
	granted, _ := grants.Load(config.GrantsFile)
	bundle.Grants, bundle.Domain = granted.For(app), config.Load().BaseDomain
	if installed, ok := readInstalled()[app]; ok {
		bundle.Store = &installed
	}
	return bundle, nil
}

func (b AppBundle) check() error {
	for path := range b.Files {
		if !appFileAllowed(b.App, path) {
			return fmt.Errorf("the bundle has a file that isn't %s's settings: %s", b.App, path)
		}
	}
	for _, grant := range b.Grants {
		if grant.App != b.App || grants.Valid(grant) != nil {
			return errors.New("the bundle has a grant that isn't " + b.App + "'s")
		}
	}
	if !snapshotRE.MatchString(b.Snapshot) {
		return errors.New("the bundle doesn't say which snapshot has the app's folder")
	}
	return nil
}

// defaultDomainHere is the grant an app needs for its usual addresses, which are under this server's default domain now.
// Only an app that could use the old server's default domain gets it.
func (b AppBundle) defaultDomainHere(domain string) []grants.Grant {
	if !grants.List(b.Grants).Has(grants.Grant{App: b.App, Kind: "sub", Name: b.Domain}) {
		return nil
	}
	return []grants.Grant{{App: b.App, Kind: "sub", Name: domain}}
}

var snapshotRE = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// appOwnFiles are app's settings outside its env folder.
func appOwnFiles(app string) []string {
	return []string{filepath.Join(config.UnitsDir, "nook-"+app+".slice"), filepath.Join(config.EnvDir, app+".env"),
		filepath.Join(config.EnvDir, app+".user.env"), filepath.Join(config.SSHKeysDir, "nook-"+app),
		loginPath(app), portsPath(app), askedPath(app), servicesStatePath(app)}
}

// appFiles is app's own settings files that exist.
func appFiles(app string) []string {
	var out []string
	for _, path := range appOwnFiles(app) {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			out = append(out, path)
		}
	}
	filepath.WalkDir(filepath.Join(config.EnvDir, app), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() && appFileAllowed(app, path) {
			out = append(out, path)
		}
		return nil
	})
	return out
}

// appFileAllowed says whether path is a settings file of app, so a bundle can't write anywhere else.
func appFileAllowed(app, path string) bool {
	path = filepath.Clean(path)
	if slices.Contains(appOwnFiles(app), path) {
		return true
	}
	inside, err := filepath.Rel(filepath.Join(config.EnvDir, app), path)
	if err != nil || inside == "." || strings.HasPrefix(inside, "..") {
		return false
	}
	kind, file, nested := strings.Cut(inside, "/")
	if !nested {
		return true
	}
	site, isEnv := strings.CutSuffix(file, ".env") // one site's settings (Scope.path)
	return isEnv && names.Site(site) && slices.Contains([]string{"site", "previews", "deploy"}, kind)
}

// restoreArriving puts an arriving app's folder and settings in place. It starts over when an earlier try stopped part
// way. The restore can take long, so it doesn't hold nook's lock: the record keeps the app's name taken.
func (h *Host) restoreArriving(bundle AppBundle) error {
	if err := h.deleteWhatIsLeft(bundle.App); err != nil {
		return err
	}
	h.say("%s: restoring its folder from %s's snapshot", bundle.App, bundle.From)
	if err := h.restoreServerApp(LoadBackupConfig(), bundle.From, bundle.App, bundle.Snapshot, bundle.UID, bundle.GID); err != nil {
		return err
	}
	unlock, err := Lock()
	if err != nil {
		return err
	}
	defer unlock()
	for path, encoded := range bundle.Files {
		content, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return err
		}
		folderMode := os.FileMode(0o755)
		if strings.HasPrefix(path, config.EnvDir) {
			folderMode = 0o700
		}
		os.MkdirAll(filepath.Dir(path), folderMode)
		if err := config.WriteAtomic(path, content, os.FileMode(bundle.Modes[path])&0o644); err != nil {
			return err
		}
	}
	granted, _ := grants.Load(config.GrantsFile)
	for _, grant := range append(bundle.Grants, bundle.defaultDomainHere(h.S.BaseDomain)...) {
		if !granted.Has(grant) {
			granted = append(granted, grant)
		}
	}
	if err := config.WriteAtomic(config.GrantsFile, []byte(granted.Text()), 0o600); err != nil {
		return err
	}
	if bundle.Store != nil {
		moved := *bundle.Store
		moved.App, moved.Package, moved.Update = bundle.App, "", nil // its packages stayed on the other server
		if err := changeInstalled(func(installed map[string]Installed) error { installed[bundle.App] = moved; return nil }); err != nil {
			return err
		}
	}
	if bundle.GitHub != "" && repoRE.MatchString(bundle.GitHub) {
		setAppRepo(bundle.App, bundle.GitHub)
	}
	systemctl("daemon-reload")
	watchAgain(bundle.App) // the record keeps it stopped from here
	if err := Firewall(); err != nil {
		h.say("firewall: %v", err)
	}
	return nil
}
