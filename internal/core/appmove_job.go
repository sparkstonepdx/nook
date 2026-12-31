package core

// The move of one app from server to server, as the server whose dashboard was asked for it runs it. That can be the
// old server, the new one, or a third that's linked with both. Where it is lives in a job on disk, appMoveJobTable is
// the only thing that changes it, and the helper takes it from step to step. So it doesn't need the web page that
// started it, and it goes on after a restart.
//
// A server that doesn't answer says nothing about the move. The job stays where it is and asks again, which is safe
// for every step (appmove.go). Only a server's own answer moves it on.

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/rpc"
	"github.com/sparkstonepdx/nook/internal/token"
)

type appJobState string

const (
	jobLeaving    appJobState = "leaving"    // the old server stops the app and backs it up
	jobArriving   appJobState = "arriving"   // the new server restores it
	jobReleasing  appJobState = "releasing"  // the old server gives it up
	jobStarting   appJobState = "starting"   // the new server starts it and checks it
	jobRemoving   appJobState = "removing"   // it runs there: a new deploy token, and the old copy goes
	jobMoved      appJobState = "moved"      // over
	jobCallingOff appJobState = "callingOff" // the new server drops it
	jobGoingBack  appJobState = "goingBack"  // the old server starts it again
	jobStayed     appJobState = "stayed"     // over: it didn't move
)

func (s appJobState) Ended() bool { return s == jobMoved || s == jobStayed }

type appJobEvent string

const (
	stepDone     appJobEvent = "done"
	stepRefused  appJobEvent = "refused"
	runsThere    appJobEvent = "it already runs on the new server"
	callOffAsked appJobEvent = "call off"
)

// appMoveJobTable is every state and what each event makes of it. An event that isn't there is refused.
var appMoveJobTable = map[appJobState]map[appJobEvent]appJobState{
	jobLeaving:    {stepDone: jobArriving, stepRefused: jobGoingBack, callOffAsked: jobGoingBack},
	jobArriving:   {stepDone: jobReleasing, stepRefused: jobCallingOff, callOffAsked: jobCallingOff},
	jobReleasing:  {stepDone: jobStarting, stepRefused: jobCallingOff, callOffAsked: jobCallingOff},
	jobStarting:   {stepDone: jobRemoving, stepRefused: jobCallingOff, callOffAsked: jobCallingOff},
	jobRemoving:   {stepDone: jobMoved, stepRefused: jobMoved},
	jobMoved:      {},
	jobCallingOff: {stepDone: jobGoingBack, runsThere: jobRemoving, callOffAsked: jobCallingOff},
	jobGoingBack:  {stepDone: jobStayed, stepRefused: jobStayed, callOffAsked: jobGoingBack},
	jobStayed:     {},
}

// AppMoveJob is a move that's going, or one that ended and nobody has put away yet.
type AppMoveJob struct {
	ID       string      `json:"id"`
	App      string      `json:"app"`
	From     string      `json:"from"`
	FromName string      `json:"fromName"`
	To       string      `json:"to"`
	ToName   string      `json:"toName"`
	By       string      `json:"by"`
	Started  time.Time   `json:"started"`
	State    appJobState `json:"state"`
	Why      string      `json:"why,omitempty"`     // why it goes back, or went back
	Problem  string      `json:"problem,omitempty"` // what it's waiting for, or what's left for a person to do
	Kept     string      `json:"kept,omitempty"`    // why the old copy stays, though the app runs on the new server
	Token    string      `json:"token,omitempty"`   // its new deploy token, until the job is put away
}

var appMoveJobsDir = func() string { return filepath.Join(config.LibDir, "app-moves") }

func appMoveJobPath(id string) string { return filepath.Join(appMoveJobsDir(), id+".json") }

func readAppMoveJob(id string) (AppMoveJob, bool) {
	var job AppMoveJob
	if !appMoveIDRE.MatchString(id) {
		return job, false
	}
	body, err := os.ReadFile(appMoveJobPath(id))
	return job, err == nil && json.Unmarshal(body, &job) == nil && appMoveJobTable[job.State] != nil
}

// AppMoveJobs is every job this server runs or ran, oldest first.
func AppMoveJobs() []AppMoveJob {
	jobs := []AppMoveJob{}
	for _, id := range recordedApps(appMoveJobsDir()) {
		if job, ok := readAppMoveJob(id); ok {
			jobs = append(jobs, job)
		}
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Started.Before(jobs[j].Started) })
	return jobs
}

func saveAppMoveJob(job AppMoveJob) error {
	os.MkdirAll(appMoveJobsDir(), 0o700)
	body, err := json.Marshal(job)
	if err != nil {
		return err
	}
	return writeToDisk(appMoveJobPath(job.ID), append(body, '\n'))
}

var appMoveJobMu sync.Mutex // one change of a job at a time; only the helper changes them

// changeAppMoveJob changes a job that's still as it was in before. It reports false when it has moved on since.
func changeAppMoveJob(before AppMoveJob, change func(*AppMoveJob) error) (bool, error) {
	appMoveJobMu.Lock()
	defer appMoveJobMu.Unlock()
	job, ok := readAppMoveJob(before.ID)
	if !ok || job.State != before.State {
		return false, nil
	}
	if err := change(&job); err != nil {
		return false, err
	}
	if err := saveAppMoveJob(job); err != nil {
		return false, err
	}
	tellMoveNews()
	return true, nil
}

func (j *AppMoveJob) moveBy(event appJobEvent, why string) error {
	next, ok := appMoveJobTable[j.State][event]
	switch {
	case ok:
	case event == callOffAsked && j.State != jobStayed:
		return fmt.Errorf("%s runs on %s already. To bring it back, move it from there", j.App, j.ToName)
	default:
		return errors.New("this move isn't at that step")
	}
	switch {
	case event == stepRefused && next.Ended():
		j.Problem = why
	case event == stepRefused, event == callOffAsked && j.Why == "":
		j.Problem, j.Why = "", why
	default:
		j.Problem = ""
	}
	if event == runsThere {
		j.Why = ""
	}
	j.State = next
	return nil
}

const appMoveIDBytes = 12

var appMoveIDRE = regexp.MustCompile(`^[0-9a-f]{24}$`)

// unknownOperation is in the answer of a server whose nook is too old to know the steps of a move.
const unknownOperation = "unknown operation"

// StartAppMove checks both servers and begins the move. Nothing has stopped when it's refused.
func StartAppMove(app, from, to, by string) (AppMoveJob, error) {
	from, to = cmp.Or(from, serverID()), cmp.Or(to, serverID())
	if from == to {
		return AppMoveJob{}, errors.New("pick another server to move it to")
	}
	if err := AppsHeld(); err != nil {
		return AppMoveJob{}, err
	}
	id := make([]byte, appMoveIDBytes)
	rand.Read(id)
	job := AppMoveJob{ID: hex.EncodeToString(id), App: app, From: from, FromName: movingServerName(from), To: to, ToName: movingServerName(to), By: by, Started: time.Now().UTC(), State: jobLeaving}
	leaving, err := job.ask(from, AppMoveAsk{Step: stepCanLeave})
	if err := couldNotBegin(job.FromName, leaving, err); err != nil {
		return AppMoveJob{}, err
	}
	arriving, err := job.ask(to, AppMoveAsk{Step: stepCanArrive, Repo: leaving.Repo})
	if err := couldNotBegin(job.ToName, arriving, err); err != nil {
		return AppMoveJob{}, err
	}
	err = betweenSteps(func() error { // a move of this whole server can't begin in between
		if err := AppsHeld(); err != nil {
			return err
		}
		appMoveJobMu.Lock()
		defer appMoveJobMu.Unlock()
		for _, other := range AppMoveJobs() {
			if other.App == app && other.From == from && !other.State.Ended() {
				return fmt.Errorf("%s is already moving to %s", app, other.ToName)
			}
		}
		return saveAppMoveJob(job)
	})
	if err != nil {
		return AppMoveJob{}, err
	}
	tellMoveNews()
	runAppMove(job.ID)
	return job, nil
}

func couldNotBegin(server string, answer AppMoveAnswer, err error) error {
	const nothingChanged = "Nothing has changed, and the app still runs"
	switch {
	case err != nil && strings.Contains(err.Error(), unknownOperation):
		return fmt.Errorf("%s runs an older nook, which can't move apps this way. Update nook there first. %s", server, nothingChanged)
	case err != nil:
		return fmt.Errorf("%s didn't answer: %v. %s", server, err, nothingChanged)
	case answer.Refused != "":
		return fmt.Errorf("%s says: %s. %s", server, answer.Refused, nothingChanged)
	}
	return nil
}

func movingServerName(id string) string {
	if link, ok := FindLink(id); ok {
		return link.Name
	}
	if me, err := linkSelf(); err == nil && id == me.ID {
		return me.Name
	}
	return id
}

// CallOffAppMove has the app go back to the old server, unless it runs on the new one already.
func CallOffAppMove(id string) error {
	for {
		job, ok := readAppMoveJob(id)
		if !ok {
			return errNoSuchMove
		}
		changed, err := changeAppMoveJob(job, func(job *AppMoveJob) error { return job.moveBy(callOffAsked, "a person called it off") })
		if err != nil || changed {
			return err
		}
	}
}

var errNoSuchMove = errors.New("there's no such move")

// PutAwayAppMove forgets a job that's over, with its token, or one that can't go on because a server doesn't answer.
// Each server keeps its own record, and the buttons to finish the move by hand.
func PutAwayAppMove(id string) error {
	appMoveJobMu.Lock()
	defer appMoveJobMu.Unlock()
	job, ok := readAppMoveJob(id)
	switch {
	case !ok:
		return errNoSuchMove
	case !job.State.Ended() && job.Problem == "":
		return fmt.Errorf("%s is still moving. Call it off instead", job.App)
	}
	err := os.Remove(appMoveJobPath(id))
	tellMoveNews()
	return err
}

// ---- taking it from step to step ----

var runningAppMoves sync.Map

// runAppMove takes a job to its end, however long that is, unless that's being done.
func runAppMove(id string) {
	if _, running := runningAppMoves.LoadOrStore(id, true); running {
		return
	}
	go func() {
		defer runningAppMoves.Delete(id)
		wait := appMoveAskAgain
		for {
			news := nextMoveNews()
			job, ok := readAppMoveJob(id)
			if !ok || job.State.Ended() {
				return
			}
			answered := make(chan error, 1)
			go func() { answered <- job.step() }()
			problem, changed := waitForAnswer(job, news, answered)
			if changed || problem == nil {
				wait = appMoveAskAgain
				continue
			}
			log.Printf("moving %s to %s: %v", job.App, job.ToName, problem)
			changeAppMoveJob(job, func(job *AppMoveJob) error { job.Problem = problem.Error(); return nil })
			waitForChange(job, nextMoveNews(), time.After(wait))
			wait = min(2*wait, appMoveAskAgainAtMost)
		}
	}()
}

// How long to wait before asking a server that didn't answer again. Nothing says when it's back.
var (
	appMoveAskAgain       = 5 * time.Second
	appMoveAskAgainAtMost = 5 * time.Minute
)

// appMoveAnswerLate is when an answer is taken for lost: a server answers within appMoveAnswerWithin, done or not.
const appMoveAnswerLate = 5 * time.Minute

// waitForAnswer waits for a step, unless the job moves on without it: it was called off, say.
func waitForAnswer(job AppMoveJob, news <-chan struct{}, answered <-chan error) (problem error, changed bool) {
	late := time.NewTimer(appMoveAnswerLate)
	defer late.Stop()
	for {
		select {
		case problem := <-answered:
			return problem, false
		case <-late.C:
			return errors.New("no answer"), false
		case <-news:
			news = nextMoveNews()
			if now, ok := readAppMoveJob(job.ID); !ok || now.State != job.State {
				return nil, true
			}
		}
	}
}

func waitForChange(job AppMoveJob, news <-chan struct{}, enough <-chan time.Time) {
	for {
		if now, ok := readAppMoveJob(job.ID); !ok || now.State != job.State {
			return
		}
		select {
		case <-news:
			news = nextMoveNews()
		case <-enough:
			return
		}
	}
}

// step asks for what the job's state needs, and moves the job on by the answer. A problem means that nothing is known
// yet: ask again.
func (j AppMoveJob) step() (problem error) {
	event, why, problem := j.stepEvent()
	if problem != nil || event == "" {
		return problem
	}
	_, err := changeAppMoveJob(j, func(job *AppMoveJob) error {
		if j.State == jobStarting && event == stepDone {
			job.Kept, why = why, ""
		}
		return job.moveBy(event, why)
	})
	return err
}

// stepEvent does the state's step. No event and no problem: the server is still working on it.
func (j AppMoveJob) stepEvent() (event appJobEvent, why string, problem error) {
	switch j.State {
	case jobLeaving:
		answer, err := j.ask(j.From, AppMoveAsk{Step: string(leaveAsked), Other: j.ToName})
		return j.eventOf(answer, err, appStopping, appStopped, appMovedAway)
	case jobArriving:
		left, err := j.ask(j.From, AppMoveAsk{Step: string(leaveAsked), Other: j.ToName})
		if event, why, problem := j.eventOf(left, err, appStopping, appStopped, appMovedAway); event != stepDone {
			return event, why, problem
		}
		if left.Bundle == nil {
			return "", "", errors.New(j.FromName + " didn't send the app's settings")
		}
		answer, err := j.ask(j.To, AppMoveAsk{Step: string(arriveAsked), Other: j.FromName, Bundle: left.Bundle})
		return j.eventOf(answer, err, appRestoring, appReady, appStarting, appArrived)
	case jobReleasing:
		answer, err := j.ask(j.From, AppMoveAsk{Step: string(releaseAsked)})
		return j.eventOf(answer, err, "", appMovedAway, appRemoving, appGone)
	case jobStarting:
		answer, err := j.ask(j.To, AppMoveAsk{Step: string(appStartAsked)})
		return j.eventOf(answer, err, appStarting, appArrived)
	case jobRemoving:
		return j.finish()
	case jobCallingOff:
		answer, err := j.ask(j.To, AppMoveAsk{Step: string(abandonAsked), Other: j.FromName})
		switch {
		case err != nil:
			return "", "", err
		case answer.State == appMoveUnknown:
			return "", "", errors.New(answer.reason(j.ID))
		case answer.ID != j.ID && answer.Problem == "": // it's busy with another move: this one never starts there
			return stepDone, "", nil
		}
		switch answer.State {
		case appArrived:
			return runsThere, "", nil
		case appDiscarding, appAbandoned: // the only states that say it never runs there
			return stepDone, "", nil
		case appHalting: // it ran there for a moment, and has to be stopped first
			return "", "", problemOf(answer)
		}
		return "", "", errors.New(cmp.Or(answer.Problem, answer.Refused, j.ToName+" hasn't stopped it"))
	case jobGoingBack:
		answer, err := j.ask(j.From, AppMoveAsk{Step: string(backAsked), Other: j.ToName})
		event, why, problem := j.eventOf(answer, err, appReturning, appStayed)
		if event == stepRefused {
			why = fmt.Sprintf("%s couldn't start it again: %s", j.FromName, why)
		}
		return event, why, problem
	}
	return "", "", nil
}

// finish gets the app's new deploy token and has the old copy deleted.
func (j AppMoveJob) finish() (event appJobEvent, why string, problem error) {
	if j.Token == "" {
		answer, err := j.ask(j.To, AppMoveAsk{Step: stepToken})
		if err != nil {
			return "", "", err
		}
		if answer.Token != "" { // without one, a person can make one on the app's Deploy page
			if _, err := changeAppMoveJob(j, func(job *AppMoveJob) error { job.Token = answer.Token; return nil }); err != nil {
				return "", "", err
			}
		}
	}
	if j.Kept != "" {
		return stepDone, "", nil
	}
	answer, err := j.ask(j.From, AppMoveAsk{Step: string(finishAsked)})
	event, why, problem = j.eventOf(answer, err, appRemoving, appGone)
	if event == stepRefused {
		why = fmt.Sprintf("The copy on %s wasn't deleted: %s. Make sure that %s doesn't run on both servers", j.FromName, why, j.App)
	}
	return event, why, problem
}

// eventOf reads a server's answer: it's still working on the step, it's done, or it won't be.
func (j AppMoveJob) eventOf(answer AppMoveAnswer, err error, working appMoveState, done ...appMoveState) (event appJobEvent, why string, problem error) {
	if err != nil {
		return "", "", err
	}
	if answer.State == appMoveUnknown {
		return "", "", errors.New(answer.reason(j.ID))
	}
	if problem := problemOf(answer); problem != nil {
		return "", "", problem
	}
	if answer.ID == j.ID {
		for _, state := range done {
			if answer.State == state {
				return stepDone, answer.Why, nil
			}
		}
		if answer.State == working {
			return "", "", nil
		}
	}
	return stepRefused, answer.reason(j.ID), nil
}

func problemOf(answer AppMoveAnswer) error {
	if answer.Problem == "" {
		return nil
	}
	return errors.New(answer.Problem)
}

func (a AppMoveAnswer) reason(id string) string {
	if a.ID == id && a.Why != "" {
		return a.Why
	}
	return cmp.Or(a.Refused, "the move was called off there")
}

// ask sends a step to a server: this one, or a linked one. An error means that nobody knows if it was done.
func (j AppMoveJob) ask(server string, ask AppMoveAsk) (AppMoveAnswer, error) {
	return askAppMoveServer(server, j, ask)
}

// askAppMoveServer is a var for tests.
var askAppMoveServer func(server string, j AppMoveJob, ask AppMoveAsk) (AppMoveAnswer, error)

func init() { askAppMoveServer = sendAppMoveStep } // here, since the helper's requests lead back to it

func sendAppMoveStep(server string, j AppMoveJob, ask AppMoveAsk) (AppMoveAnswer, error) {
	req := rpc.Request{Op: "appMoveStep", By: j.By, Params: map[string]string{"app": j.App, "id": j.ID, "step": ask.Step, "other": ask.Other, "repo": ask.Repo}}
	if ask.Bundle != nil {
		bundle, err := json.Marshal(ask.Bundle)
		if err != nil {
			return AppMoveAnswer{}, err
		}
		req.Set = map[string]string{"bundle": string(bundle)}
	}
	var resp rpc.Response
	if server == serverID() {
		resp = Dispatch(&req)
	} else {
		req.Nonce = token.Nonce() // two alike in one second would otherwise sign the same, and the second look like a replay
		body, err := json.Marshal(req)
		if err != nil {
			return AppMoveAnswer{}, err
		}
		out, err := LinkSend(server, "POST", "/api/v1/link/rpc", body)
		if err != nil {
			return AppMoveAnswer{}, err
		}
		if err := json.Unmarshal(out, &resp); err != nil {
			return AppMoveAnswer{}, errors.New("its answer didn't make sense")
		}
	}
	if resp.Error != "" {
		return AppMoveAnswer{}, errors.New(resp.Error)
	}
	var answer AppMoveAnswer
	if err := json.Unmarshal(resp.Data, &answer); err != nil {
		return AppMoveAnswer{}, errors.New("its answer didn't make sense")
	}
	return answer, nil
}
