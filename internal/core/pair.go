package core

// Moving to a new server (#68 part 3). The old server makes a one-time pairing code; the new one, freshly
// installed, takes it and does the rest:
//
//	1. hello    the old server hands over its backup settings (same bucket, same password) and its id
//	2. prepare  the old server stops its apps (so nothing changes after the last snapshot) and backs up once more
//	3. the new server restores that backup (restore-server, taking over the old id), with its apps held
//	4. start    the new server asks the old one whether it may start them. Only a yes starts anything, and the old
//	            server says yes once, so calling the move off there and starting here can't both happen
//	5. you point DNS at the new address; the old server stays as it is, apps stopped, until you retire it
//	   (`nook-admin move resume` on it starts its apps again if you call the move off)
//
// movestate.go holds which step each side is at. A new server on an older nook asks for "stop" in place of prepare
// and start: it starts its apps right after its restore, so the old server counts as moved from the moment it answers.
//
// The code is the old dashboard's address and a secret, good for 24 hours. The new server talks to the old one
// over HTTPS at /api/v1/pair/STEP with the secret as its bearer token; the old server keeps only its hash.
// If the connection breaks during the last backup, that backup goes on; asking again waits for the same one.
// Downtime is the final backup plus the restore, then DNS.
//
// The same pairing, kept, is where adopting fits later: two servers both serving, an app moved between them by
// restoring its snapshot from the other server's id (the per-app restore already takes --from).

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
)

var (
	pairFile = "/etc/nook/pair.json"
	pairRE   = regexp.MustCompile(`^nookpair_([A-Za-z0-9.-]+(?::[0-9]{1,5})?)/([A-Za-z0-9_-]{43})$`)
)

const pairTTL = 24 * time.Hour

type pairState struct {
	Hash    string `json:"hash"`
	Expires int64  `json:"expires"`
}

func readPair() pairState {
	var p pairState
	if b, err := os.ReadFile(pairFile); err == nil {
		json.Unmarshal(b, &p)
	}
	return p
}

func writePair(p pairState) error {
	b, _ := json.MarshalIndent(p, "", "  ")
	return config.WriteAtomic(pairFile, b, 0o600)
}

func pairHash(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// spendPairCode makes the current code useless.
func spendPairCode() error { return writePair(pairState{}) }

// canMoveAway says why this server's apps can't move to a new one now, if they can't.
func canMoveAway() error {
	switch readMoveState() {
	case moveServing, moveStopping, moveStopped:
		return nil
	}
	return AppsHeld()
}

// PairCode makes this server's one-time pairing code (replacing any earlier one).
func (h *Host) PairCode() (string, error) {
	if err := canMoveAway(); err != nil {
		return "", err
	}
	d := config.LoadDashboard()
	if d.Host == "" {
		return "", errors.New("set the dashboard's address first (Domains page): the new server reaches this one there")
	}
	b := make([]byte, 32)
	rand.Read(b)
	secret := base64.RawURLEncoding.EncodeToString(b)
	p := readPair()
	p.Hash, p.Expires = pairHash(secret), time.Now().Add(pairTTL).Unix()
	if err := writePair(p); err != nil {
		return "", err
	}
	return "nookpair_" + d.Host + "/" + secret, nil
}

// pairCheck says whether secret is this server's current pairing code.
func pairCheck(secret string) error {
	p := readPair()
	if p.Hash == "" || time.Now().Unix() > p.Expires {
		return errors.New("no pairing code is waiting: make one on the old server with nook-admin move code")
	}
	return pairMatches(p, secret)
}

func pairMatches(p pairState, secret string) error {
	if subtle.ConstantTimeCompare([]byte(pairHash(secret)), []byte(p.Hash)) != 1 {
		return errors.New("that pairing code isn't this server's")
	}
	return nil
}

// PairHello is what the old server tells the new one: its id and its backup settings, secrets included.
type PairHello struct {
	ServerID string `json:"serverId"`
	Repo     string `json:"repo"`
	KeyID    string `json:"keyId"`
	Secret   string `json:"secret"`
	Password string `json:"password"`
	Apps     int    `json:"apps"`
	// AsksFirst: this server knows the prepare and start steps. An older nook doesn't send it.
	AsksFirst bool `json:"asksFirst"`
}

// PairStep runs one step of a move on the old server, for a caller holding the pairing code.
func (h *Host) PairStep(secret, step string) (any, error) {
	if step == "start" { // the code may run out during a long restore: what counts is that it's still this move's
		return h.letNewServerStart(secret)
	}
	if err := pairCheck(secret); err != nil {
		return nil, err
	}
	c := LoadBackupConfig()
	if readMoveState() == moveMoved {
		return nil, errAlreadyMoved
	}
	if err := canMoveAway(); err != nil {
		return nil, err
	}
	switch step {
	case "hello":
		if !c.Configured() {
			return nil, errors.New("this server has no backups set up: set them up first (Backups page), since moving goes through them")
		}
		return PairHello{ServerID: c.ServerID, Repo: c.Repo, KeyID: c.KeyID, Secret: c.secret, Password: c.password, Apps: len(Apps()), AsksFirst: true}, nil
	case "prepare":
		if err := h.prepareToMove(nil); err != nil {
			return nil, err
		}
		return PairAnswer{ServerID: c.ServerID}, nil
	case "stop": // from an older nook, which won't ask before it starts the apps, or go on with a store update
		if err := h.prepareToMove(noUnfinishedUpdates); err != nil {
			return nil, err
		}
		return h.letNewServerStart(secret)
	}
	return nil, fmt.Errorf("unknown step %q", step)
}

// PairAnswer is a yes to a step.
type PairAnswer struct {
	ServerID string `json:"serverId"`
}

func (h *Host) letNewServerStart(secret string) (any, error) {
	p := readPair()
	if p.Hash == "" {
		return nil, errCalledOff
	}
	if err := pairMatches(p, secret); err != nil {
		return nil, err
	}
	if err := moveBy(startAsked, moveWork{}); err != nil {
		return nil, err
	}
	return PairAnswer{ServerID: LoadBackupConfig().ServerID}, nil
}

type finalBackup struct {
	finished chan struct{}
	err      error // once finished
}

var (
	finalBackupMu      sync.Mutex
	runningFinalBackup *finalBackup // nil when none runs
)

func noUnfinishedUpdates(moveState) error {
	for _, rec := range readInstalled() {
		if rec.Update != nil {
			return fmt.Errorf("%w. Try the move again after that", stillUpdating(rec))
		}
	}
	return nil
}

// prepareToMove stops the apps and takes the last backup, unless refuse has a reason not to. Asked again while that
// runs, it waits for the same one.
func (h *Host) prepareToMove(refuse func(moveState) error) error {
	finalBackupMu.Lock()
	if running := runningFinalBackup; running != nil {
		finalBackupMu.Unlock()
		<-running.finished
		return running.err
	}
	mine := &finalBackup{finished: make(chan struct{})}
	runningFinalBackup = mine
	finalBackupMu.Unlock()

	mine.err = h.takeFinalBackup(refuse)

	finalBackupMu.Lock()
	runningFinalBackup = nil
	finalBackupMu.Unlock()
	close(mine.finished)
	return mine.err
}

func (h *Host) takeFinalBackup(refuse func(moveState) error) error {
	// everything that can be refused is refused here, while the apps still run
	c := LoadBackupConfig()
	if !c.Configured() {
		return errNoBackups
	}
	lock, err := lockBackups()
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := EnsureRestic(h.Out); err != nil {
		return err
	}
	if err := ensureMoveGate(); err != nil {
		return err
	}
	h.say("moving: stopping every app, then a last backup")
	refuseOrWait := func(before moveState) error {
		if err := anyMoveGoing(); err != nil {
			return err
		}
		if refuse == nil {
			return nil
		}
		return refuse(before)
	}
	stopApps := moveWork{beforeSaving: refuseOrWait, afterSaving: func(moveState) error { h.stopAllApps(); return nil }}
	if err := moveBy(lastBackupAsked, stopApps); err != nil {
		return err
	}
	if backupErr := h.backupEverything(c, "moving to another server", func() {}); backupErr != nil {
		startApps := moveWork{afterSaving: func(moveState) error { h.startAllApps(); return nil }}
		if err := moveBy(lastBackupFailed, startApps); err != nil { // nothing moved: carry on serving
			return err
		}
		return fmt.Errorf("the last backup failed, so the apps are running again: %v", backupErr)
	}
	return moveBy(lastBackupDone, moveWork{})
}

// stopAllApps stops every app's sites and cron timers, leaving them as they are on disk. The move's state keeps their
// files from being published.
func (h *Host) stopAllApps() {
	noteHold()
	for _, app := range Apps() {
		for _, site := range RunningSites(app) {
			systemctl("stop", UnitName(app, site))
		}
		for _, job := range CronJobs(app) {
			systemctl("stop", CronUnit(app, job)+".timer")
		}
	}
}

// startAllApps undoes stopAllApps, and has what arrived in between published. An app that was stopped to move by
// itself stays stopped: another server may run it.
func (h *Host) startAllApps() {
	for _, app := range Apps() {
		if isUnwatched(app) || heldByMove(app) != nil {
			continue
		}
		for _, site := range RunningSites(app) {
			systemctl("start", UnitName(app, site))
		}
		for _, job := range CronJobs(app) {
			systemctl("start", CronUnit(app, job)+".timer")
		}
		askForSync(app)
	}
}

// ---- the new server's side ----

// pairClient talks to the old server (a var for tests). The last backup takes as long as it takes, so it has no
// time limit of its own; the steps that answer at once get pairAnswerLimit.
var pairClient = &http.Client{}

const pairAnswerLimit = 2 * time.Minute

// pairBase is how the new server reaches the old one: https and its dashboard address (a var for tests).
var pairBase = func(host string) string { return "https://" + host }

// errNoAnswer: the old server may or may not have done the step.
var errNoAnswer = errors.New("no answer from the old server")

func pairCall(host, secret, step string, out any) error {
	ctx := context.Background()
	if step == "hello" || step == "start" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, pairAnswerLimit)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, "POST", pairBase(host)+"/api/v1/pair/"+step, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := pairClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w at %s: %v", errNoAnswer, host, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%w at %s: %v", errNoAnswer, host, err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		json.Unmarshal(b, &e)
		said := cmp.Or(e.Error, resp.Status)
		if resp.StatusCode >= http.StatusInternalServerError { // nook there, or something in front of it, gave up waiting
			return fmt.Errorf("%w at %s: %s", errNoAnswer, host, said)
		}
		return fmt.Errorf("the old server (%s) said: %s", step, said)
	}
	return json.Unmarshal(b, out)
}

// moveApps is this server's apps (a var for tests).
var moveApps = Apps

// moveRestore is RestoreServer (a var for tests).
var moveRestore = func(h *Host, r ServerRestore) error { return h.RestoreServer(r) }

const (
	runItAgain = "To try again, run the same nook-admin move from command here"
	goBack     = "To go back to the old server, run nook-admin move resume there. That starts its apps and its backups again"
)

// MoveFrom moves the server behind code onto this one, which should be a fresh install.
func (h *Host) MoveFrom(code string) error {
	m := pairRE.FindStringSubmatch(strings.TrimSpace(code))
	if m == nil {
		return errors.New("a pairing code looks like nookpair_admin.example.com/…: make one on the old server with nook-admin move code")
	}
	host, secret := m[1], m[2]
	state := readMoveState()
	if _, err := nextMoveState(state, arrivalBegan); err != nil {
		return AppsHeld()
	}
	tryingAgain := state == moveArriving
	if apps := moveApps(); len(apps) > 0 && !tryingAgain {
		return fmt.Errorf("this server already has apps (%s): move onto a fresh install", strings.Join(apps, ", "))
	}
	var hello PairHello
	h.say("asking %s for its backup settings", host)
	if err := pairCall(host, secret, "hello", &hello); err != nil {
		return err
	}
	h.say("%s (%d apps) backs up to %s", hello.ServerID, hello.Apps, hello.Repo)
	if _, err := h.SetBackup(BackupSetup{Repo: hello.Repo, KeyID: hello.KeyID, Secret: hello.Secret, Password: hello.Password}); err != nil {
		return fmt.Errorf("connecting to its backups: %v", err)
	}
	h.say("stopping its apps and taking a last backup (its sites are down from here until DNS points here)")
	stopStep := "stop"
	if hello.AsksFirst {
		stopStep = "prepare"
	}
	var answer PairAnswer
	if err := pairCall(host, secret, stopStep, &answer); errors.Is(err, errNoAnswer) {
		return fmt.Errorf("%v\nThe old server's apps may be stopped, and its last backup may still be running. Nothing has started here.\n%s: it waits for that backup.\n%s.", err, runItAgain, goBack)
	} else if err != nil {
		return err
	}
	askToStart := func() error {
		if !hello.AsksFirst {
			return nil
		}
		h.say("asking the old server whether the apps may start here")
		return pairCall(host, secret, "start", &answer)
	}
	if err := moveRestore(h, ServerRestore{From: hello.ServerID, Force: tryingAgain, BeforeStart: askToStart}); err != nil {
		if !errors.Is(err, errPartlyRestored) {
			return fmt.Errorf("%v\nNothing has started here.\n%s.\n%s.\nIf the old server is off for good, run nook-admin move resume --other-server-is-off here to start the apps here", err, runItAgain, goBack)
		}
		return fmt.Errorf("%v\nThe other apps run here now. The old server still has everything, with its apps stopped", err)
	}
	ip := config.Load().SSHHost
	h.say("moved. Point DNS for every domain the old server served (the Domains page lists them) at %s; the old server keeps its apps stopped until you retire it.", cmp.Or(ip, "this server's address"))
	return nil
}
