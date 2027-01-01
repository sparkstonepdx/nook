package core

// Moving an app's service to another provider with its data (#42 step 4), such as from postgres-16 to
// postgres-17. Never in place: the new major runs beside the old one, and each consumer moves on its own.
//
//  1. The consumer stops, its cron jobs too, and stays stopped (apphold.go), so nothing writes while it's copied.
//  2. The new provider sets the consumer up (its provision hook): a login and an empty database.
//  3. The old provider's export hook (./export.sh APP, as the old provider's user) streams the consumer's data into
//     the new one's import hook (./import.sh APP, as the new provider's user). nook only pipes the bytes between
//     them; neither user can read the other's files.
//  4. The binding moves to the new provider and the consumer starts with its new env. The old provider lets it go
//     (deprovision), which keeps its copy of the data until you remove that instance.
//
// The helper does it, and Migration.State says how far it is. nextMigrationState is the table. Until the copy is
// complete the binding is the old one, so whatever stops a move before that ends with the app on its old data, as it
// was. After it, the move only goes forward.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/inotify"
)

// migrateTimeout bounds the copy; a var for tests.
var migrateTimeout = 2 * time.Hour

// MigrateTarget is a provider the consumer's binding could move to, for the dashboard.
type MigrateTarget struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
}

// migrateTargets lists the providers b could move to with its data: same interface, ready, accepted by the
// consumer's needs, with an import hook, when b's provider has an export hook.
func migrateTargets(b Binding, provs []Provider) []MigrateTarget {
	var from *Provider
	for i := range provs {
		if provs[i].ID == b.Provider && provs[i].Interface == b.Interface {
			from = &provs[i]
		}
	}
	if from == nil || from.spec.Export == "" {
		return nil
	}
	wants := consumerNeeds(b.App, b.Interface)
	var out []MigrateTarget
	for _, p := range provs {
		if p.Interface == b.Interface && p.ID != b.Provider && p.Ready && p.spec.Import != "" && p.app != b.App && acceptsAll(wants, p.Version) {
			out = append(out, MigrateTarget{ID: p.ID, Version: p.Version})
		}
	}
	return out
}

type migrationState string

const (
	dataCopying   migrationState = "copying"   // the app is stopped, and the new provider gets a copy
	dataSwitching migrationState = "switching" // the copy is complete: giving the app its new binding
	dataSettling  migrationState = "settling"  // the app has its new binding: both providers hear about it
	dataUndoing   migrationState = "undoing"   // not moved: the new provider lets the app go again
	dataStarting  migrationState = "starting"  // starting the app, on whichever data it has now
	dataEnded     migrationState = "ended"     // Error says why when it didn't move
)

func (s migrationState) ended() bool { return s == dataEnded }

// holds says that the app has to stay stopped.
func (s migrationState) holds() bool { return !s.ended() && s != dataStarting }

type migrationEvent string

const (
	dataCopied     migrationEvent = "copied"
	dataNotCopied  migrationEvent = "couldn't be copied"
	dataSwitched   migrationEvent = "switched"
	dataNotSwitch  migrationEvent = "couldn't be switched"
	dataSettled    migrationEvent = "settled"
	dataUndone     migrationEvent = "undone"
	dataStarted    migrationEvent = "started"
	dataCallOff    migrationEvent = "call off"
	dataHelperDied migrationEvent = "nook's helper started"
)

var errDataMoved = errors.New("the data is copied already, so this move can't be called off. To go back, move it again")

// nextMigrationState is the whole table: the state after event, or why event is refused.
func nextMigrationState(state migrationState, event migrationEvent) (migrationState, error) {
	switch state {
	case dataCopying:
		switch event {
		case dataCopied:
			return dataSwitching, nil
		case dataNotCopied, dataCallOff, dataHelperDied: // half a copy is no use to anyone
			return dataUndoing, nil
		}
	case dataSwitching:
		switch event {
		case dataSwitched:
			return dataSettling, nil
		case dataNotSwitch:
			return dataUndoing, nil
		case dataHelperDied:
			return state, nil
		case dataCallOff:
			return state, errDataMoved
		}
	case dataSettling:
		switch event {
		case dataSettled:
			return dataStarting, nil
		case dataHelperDied:
			return state, nil
		case dataCallOff:
			return state, errDataMoved
		}
	case dataUndoing:
		switch event {
		case dataUndone:
			return dataStarting, nil
		case dataHelperDied, dataCallOff:
			return state, nil
		}
	case dataStarting:
		switch event {
		case dataStarted:
			return dataEnded, nil
		case dataHelperDied, dataCallOff:
			return state, nil
		}
	case dataEnded:
		if event == dataHelperDied {
			return state, nil
		}
	}
	return state, errors.New("this move isn't at that step")
}

// Migration is an app's move to another provider: the one that's going, or the last one for 10 minutes after it ended.
type Migration struct {
	App       string         `json:"app"`
	Interface string         `json:"interface"`
	From      string         `json:"from"`
	To        string         `json:"to"`
	Started   time.Time      `json:"started"`
	State     migrationState `json:"state"`
	Done      bool           `json:"done,omitempty"`    // State is ended, for a dashboard on an older nook
	Error     string         `json:"error,omitempty"`   // why it didn't move
	Problem   string         `json:"problem,omitempty"` // what stops the work of this state for now
	Out       string         `json:"out,omitempty"`
	Old       *Binding       `json:"old,omitempty"` // the app's passwords are in these two, so the file is only root's
	New       *Binding       `json:"new,omitempty"`
}

var migrationsDir = func() string { return filepath.Join(config.LibDir, "migrations") }

func migrationPath(app string) string { return filepath.Join(migrationsDir(), app+".json") }

func readMigration(app string) (Migration, bool) {
	body, err := os.ReadFile(migrationPath(app))
	var move Migration
	if err != nil || json.Unmarshal(body, &move) != nil {
		return Migration{}, false
	}
	if move.State == "" { // from an older nook: the update to this one ended it part way
		move.State = dataCopying
		if move.Done {
			move.State = dataEnded
		}
	}
	return move, true
}

func saveMigration(move Migration) error {
	os.MkdirAll(migrationsDir(), 0o755)
	move.Done = move.State.ended()
	body, err := json.Marshal(move)
	if err != nil {
		return err
	}
	return writeToDisk(migrationPath(move.App), body)
}

var migrationMu sync.Mutex // one change of a record at a time; only the helper changes them

// moveDataBy moves app's record by event. change, when given, adds to it.
func moveDataBy(app string, event migrationEvent, change func(*Migration)) error {
	migrationMu.Lock()
	defer migrationMu.Unlock()
	move, ok := readMigration(app)
	if !ok {
		return fmt.Errorf("%s's data isn't moving", app)
	}
	next, err := nextMigrationState(move.State, event)
	if err != nil {
		return err
	}
	if next != move.State {
		move.Problem = ""
	}
	move.State = next
	if change != nil {
		change(&move)
	}
	if err := saveMigration(move); err != nil {
		return err
	}
	tellMoveNews()
	return nil
}

func (h *Host) migrationStuck(app string, problem error) {
	h.say("moving %s's data: %v", app, problem)
	migrationMu.Lock()
	defer migrationMu.Unlock()
	if move, ok := readMigration(app); ok {
		move.Problem = problem.Error()
		saveMigration(move)
		tellMoveNews()
	}
}

// Migrations is every move that's going, or that ended in the last 10 minutes.
func Migrations() []Migration {
	out := []Migration{}
	for _, app := range recordedApps(migrationsDir()) {
		move, ok := readMigration(app)
		if !ok {
			continue
		}
		if info, err := os.Stat(migrationPath(app)); err == nil && move.State.ended() && time.Since(info.ModTime()) > jobKeep {
			os.Remove(migrationPath(app))
			continue
		}
		move.Old, move.New = nil, nil
		out = append(out, move)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.Before(out[j].Started) })
	return out
}

// providesToAMove says that app is one of the two providers of a move that's going.
func providesToAMove(app string) error {
	for _, consumer := range recordedApps(migrationsDir()) {
		move, ok := readMigration(consumer)
		if !ok || move.State.ended() {
			continue
		}
		from, _ := splitAppProvider(move.From)
		to, _ := splitAppProvider(move.To)
		if app == from || app == to {
			return fmt.Errorf("%s's data is moving from %s to %s. Try again when that's done", consumer, move.From, move.To)
		}
	}
	return nil
}

// checkMigration finds the binding to move and the provider's whole id, or says why it can't move. to may be a
// provider id ("app:postgres-17/postgres") or just the providing app's name when it has one site providing iface.
func checkMigration(app, iface, to string) (old Binding, provider string, err error) {
	if _, err := LookupApp(app); err != nil {
		return old, "", err
	}
	bindings := readBindings()
	at := slices.IndexFunc(bindings, func(b Binding) bool { return b.App == app && b.Interface == iface })
	if at < 0 {
		return old, "", fmt.Errorf("%s has no %s binding to move", app, iface)
	}
	old = bindings[at]
	providers := Providers()
	if !strings.HasPrefix(to, "app:") {
		var ids []string
		for _, p := range providers {
			if p.Interface == iface && p.app == to {
				ids = append(ids, p.ID)
			}
		}
		if len(ids) != 1 {
			return old, "", fmt.Errorf("%s provides %s from %d sites; name one, like app:%s/SITE", to, iface, len(ids), to)
		}
		to = ids[0]
	}
	if to == old.Provider {
		return old, "", fmt.Errorf("%s already gets %s from %s", app, iface, to)
	}
	src, ok := findProvider(old.Provider, iface)
	if !ok {
		return old, "", fmt.Errorf("%s isn't providing %s any more, so there's nothing to copy from", old.Provider, iface)
	}
	dst, ok := findProvider(to, iface)
	if !ok {
		return old, "", fmt.Errorf("%s doesn't provide %s", to, iface)
	}
	fits := slices.ContainsFunc(migrateTargets(old, providers), func(target MigrateTarget) bool { return target.ID == to })
	switch {
	case src.spec.Export == "":
		return old, "", fmt.Errorf("%s can't hand over its data (it has no export hook); bind %s to %s instead to start empty", src.ID, app, to)
	case dst.spec.Import == "":
		return old, "", fmt.Errorf("%s can't take data in (it has no import hook)", to)
	case !dst.Ready:
		return old, "", fmt.Errorf("%s isn't running", to)
	case !fits:
		return old, "", fmt.Errorf("%s needs %s; %s provides %s", app, needsText(iface, consumerNeeds(app, iface)), to, dst.Version)
	}
	for _, provider := range []string{src.app, dst.app} {
		if err := notMoving(provider); err != nil {
			return old, "", err
		}
	}
	return old, to, nil
}

// StartMigrate checks that the move can start, and leaves the rest to the helper.
func StartMigrate(app, iface, to string) error {
	err := betweenSteps(func() error { // a sync that's going finishes first, and none begins after
		if err := AppsHeld(); err != nil {
			return err
		}
		if err := notInAnyMove(app); err != nil {
			return err
		}
		if isPaused(app) || isUnwatched(app) {
			return fmt.Errorf("%s is being backed up or restored: try again when that's done", app)
		}
		old, provider, err := checkMigration(app, iface, to)
		if err != nil {
			return err
		}
		return saveMigration(Migration{App: app, Interface: iface, From: old.Provider, To: provider, Started: time.Now().UTC(), State: dataCopying, Old: &old})
	})
	if err != nil {
		return err
	}
	tellMoveNews()
	migrationTurns.changed(app)
	return nil
}

// CallOffMigrate ends a move whose copy isn't complete, or tries again what a move is stuck on.
func CallOffMigrate(app string) error {
	if err := moveDataBy(app, dataCallOff, func(move *Migration) {
		if move.State == dataUndoing && move.Error == "" {
			move.Error = "you called it off"
		}
	}); err != nil {
		if move, ok := readMigration(app); !ok || move.Problem == "" {
			return err
		}
	}
	migrationTurns.changed(app)
	return nil
}

// AwaitMigrate waits until app's move is over, however long that is, and returns what it printed.
func AwaitMigrate(app string) (string, error) {
	changes, err := inotify.Open()
	if err != nil {
		return "", err
	}
	defer changes.Close()
	os.MkdirAll(migrationsDir(), 0o755)
	if _, err := changes.AddFolder(migrationsDir(), syscall.IN_MOVED_TO); err != nil {
		return "", err
	}
	for {
		move, ok := readMigration(app)
		switch {
		case !ok:
			return "", fmt.Errorf("%s's data isn't moving", app)
		case move.State.ended() && move.Error != "":
			return move.Out, errors.New(move.Error)
		case move.State.ended():
			return move.Out, nil
		case move.Problem != "":
			return move.Out, errors.New(move.Problem)
		}
		if _, err := changes.Next(); err != nil {
			return "", err
		}
	}
}

// ---- the work of each state ----

var migrationTurns = appTurns{turns: map[string]syncTurn{}}

func init() {
	migrationTurns.run = func(app string) {
		for advanceMigration(app) {
		}
	}
}

// recoverMigrations goes on, as the helper starts, with the moves the last one was doing.
func recoverMigrations() {
	for _, app := range recordedApps(migrationsDir()) {
		move, ok := readMigration(app)
		if !ok || move.State.ended() {
			continue
		}
		err := moveDataBy(app, dataHelperDied, func(after *Migration) {
			if after.State == dataUndoing && after.Error == "" {
				after.Error = "nook restarted during the copy"
			}
		})
		if err != nil {
			log.Printf("moving %s's data: %v", app, err)
		}
		migrationTurns.changed(app)
	}
}

// advanceMigration does the work of a move's state and moves it on. False when it's over, or stuck.
func advanceMigration(app string) bool {
	move, ok := readMigration(app)
	if !ok || move.State.ended() {
		return false
	}
	var said bytes.Buffer
	h := New(io.MultiWriter(log.Writer(), &said))
	var event migrationEvent
	var failed, stuck error // failed: the move goes back. stuck: it stays in this state
	switch move.State {
	case dataCopying:
		event = dataCopied
		if failed = h.copyData(move); failed != nil {
			event = dataNotCopied
		}
	case dataSwitching:
		event = dataSwitched
		if failed = h.bindInstead(*move.New); failed != nil {
			event = dataNotSwitch
		}
	case dataSettling:
		event, stuck = dataSettled, h.settleProviders(move)
	case dataUndoing:
		event, stuck = dataUndone, h.undoMigration(move)
	case dataStarting:
		event, stuck = dataStarted, h.startHeld(app) // the sync it asks for also publishes static sites the new provider works on
	}
	if stuck != nil {
		h.migrationStuck(app, stuck)
		return false
	}
	err := moveDataBy(app, event, func(after *Migration) {
		after.Out += said.String()
		if after.State.ended() {
			after.Old, after.New = nil, nil
		}
		if failed != nil && after.Error == "" {
			after.Error = failed.Error()
		}
	})
	if err != nil { // it was called off meanwhile, or the record can't be written
		now, _ := readMigration(app)
		if now.State == move.State {
			h.migrationStuck(app, err)
			return false
		}
	}
	return true
}

func providersOf(move Migration) (src, dst Provider, err error) {
	src, ok := findProvider(move.From, move.Interface)
	if !ok {
		return src, dst, fmt.Errorf("%s isn't providing %s any more", move.From, move.Interface)
	}
	dst, ok = findProvider(move.To, move.Interface)
	if !ok {
		return src, dst, fmt.Errorf("%s doesn't provide %s any more", move.To, move.Interface)
	}
	return src, dst, nil
}

func (h *Host) copyData(move Migration) error {
	src, dst, err := providersOf(move)
	if err != nil {
		return err
	}
	h.say("stopping %s while its %s data is copied", move.App, move.Interface)
	if err := h.stopAndHold(move.App); err != nil {
		return err
	}
	raw := make([]byte, 24)
	rand.Read(raw)
	binding := Binding{App: move.App, Interface: move.Interface, Provider: move.To, As: move.Old.As, Token: base64.RawURLEncoding.EncodeToString(raw), Created: time.Now().Unix()}
	if dst.spec.Provision != "" {
		h.say("%s is setting up %s for %s", move.To, move.Interface, move.App)
		if binding.Values, err = provision(dst, binding); err != nil {
			return fmt.Errorf("%s couldn't set up %s for %s: %v", move.To, move.Interface, move.App, err)
		}
	}
	if err := addNewBinding(move, binding); err != nil {
		return err
	}
	h.say("copying %s's %s data from %s to %s", move.App, move.Interface, move.From, move.To)
	start := time.Now()
	n, err := runMigrateHooks(whileCopying(move), src, dst, *move.Old, binding)
	if err != nil {
		return fmt.Errorf("copying failed: %v", err)
	}
	h.say("copied %s in %s", sizeText(float64(n)), time.Since(start).Round(time.Second))
	return nil
}

func addNewBinding(move Migration, binding Binding) error {
	migrationMu.Lock()
	defer migrationMu.Unlock()
	now, ok := readMigration(move.App)
	if !ok || now.State != dataCopying {
		return errors.New("it was called off")
	}
	now.New = &binding
	return saveMigration(now)
}

// whileCopying ends when the move is called off, which stops the copy.
func whileCopying(move Migration) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer cancel()
		for {
			news := nextMoveNews()
			if now, ok := readMigration(move.App); !ok || now.State != dataCopying {
				return
			}
			<-news
		}
	}()
	return ctx
}

// bindInstead gives the app binding in place of the one it has for that service, and the env that goes with it. The
// app's env is still the one it had when this fails.
func (h *Host) bindInstead(binding Binding) error {
	unlock, err := Lock()
	if err != nil {
		return err
	}
	defer unlock()
	kept := slices.DeleteFunc(readBindings(), func(b Binding) bool { return b.App == binding.App && b.Interface == binding.Interface })
	if err := writeBindings(append(kept, binding)); err != nil {
		return err
	}
	return writeConsumerEnv(binding.App)
}

func (h *Host) settleProviders(move Migration) error {
	h.say("moved %s's %s from %s to %s", move.App, move.Interface, move.From, move.To)
	h.deprovision(*move.Old)
	h.tellProviders(move)
	if app, site := splitAppProvider(move.To); PortOf(app, site) > 0 {
		h.restartSites(app, []string{site}) // it reads its list of apps as it starts
	}
	h.say("%s still has its copy; remove it once nothing else uses it", move.From)
	return nil
}

func (h *Host) undoMigration(move Migration) error {
	if move.Old != nil {
		if err := h.bindInstead(*move.Old); err != nil {
			return err
		}
	}
	unwanted := Binding{App: move.App, Interface: move.Interface, Provider: move.To}
	if move.New != nil {
		unwanted = *move.New
	}
	h.deprovision(unwanted)
	h.tellProviders(move)
	h.say("%s is back on %s, unchanged", move.App, move.From)
	return nil
}

// tellProviders gives both providers their list of apps.
func (h *Host) tellProviders(move Migration) {
	for _, id := range []string{move.From, move.To} {
		writeProviderEnv(splitAppProvider(id))
	}
	applyFirewall()
}

// runMigrateHooks pipes src's export hook into dst's import hook and returns how many bytes went across.
var runMigrateHooks = func(ctx context.Context, src, dst Provider, old, nb Binding) (int64, error) {
	exp, err := migrateCmd(src, src.spec.Export, old)
	if err != nil {
		return 0, err
	}
	imp, err := migrateCmd(dst, dst.spec.Import, nb)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeoutCause(ctx, migrateTimeout, fmt.Errorf("still running after %s", migrateTimeout))
	defer cancel()
	return pipeHooks(ctx, exp, imp)
}

// migrateCmd is a provider hook as its own user in its site folder, with the consumer as its argument.
func migrateCmd(p Provider, run string, b Binding) (*exec.Cmd, error) {
	if !hookRE.MatchString(run) || strings.Contains(run, "..") {
		return nil, fmt.Errorf("a hook is a script in the site folder, like ./export.sh, not %q", run)
	}
	u, err := LookupApp(p.app)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(u.Home, "sites", p.site)
	cmd := exec.Command(filepath.Join(dir, run), b.App)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(u.UID), Gid: uint32(u.GID), Groups: []uint32{}}, Setpgid: true}
	cmd.Dir = dir
	extra := map[string]string{"NOOK_CONSUMER": b.App, "NOOK_CONSUMER_USER": "nook-" + b.App, "NOOK_INTERFACE": b.Interface}
	if p.port > 0 {
		extra["PORT"] = strconv.Itoa(p.port)
	}
	cmd.Env = hookEnv(u, p.site, extra)
	return cmd, nil
}

// pipeHooks runs exp | imp: both must exit 0. Their stderr (the last 8 KB each) is in the error. Each runs in its
// own process group, so the end of ctx or a failed side stops everything either one started (pg_dump under a script).
func pipeHooks(ctx context.Context, exp, imp *exec.Cmd) (int64, error) {
	for _, c := range []*exec.Cmd{exp, imp} {
		if c.SysProcAttr == nil {
			c.SysProcAttr = &syscall.SysProcAttr{}
		}
		c.SysProcAttr.Setpgid = true
	}
	kill := func(c *exec.Cmd) {
		if c.Process != nil {
			syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		}
	}
	r, w, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	expErr, impErr := &limited{b: &bytes.Buffer{}, max: 8 << 10}, &limited{b: &bytes.Buffer{}, max: 8 << 10}
	out, err := exp.StdoutPipe()
	if err != nil {
		r.Close()
		w.Close()
		return 0, err
	}
	exp.Stderr, imp.Stderr, imp.Stdout, imp.Stdin = expErr, impErr, impErr, r
	if err := imp.Start(); err != nil {
		r.Close()
		w.Close()
		return 0, err
	}
	r.Close()
	if err := exp.Start(); err != nil {
		w.Close()
		kill(imp)
		imp.Wait()
		return 0, err
	}
	stopKilling := context.AfterFunc(ctx, func() { kill(exp); kill(imp) })
	defer stopKilling()
	impDone := make(chan error, 1)
	go func() { impDone <- imp.Wait() }()
	n, cerr := io.Copy(w, out)
	w.Close()
	if cerr != nil { // the import side went away: stop the export too
		kill(exp)
		io.Copy(io.Discard, out)
	}
	eerr := exp.Wait()
	ierr := <-impDone
	var msgs []string
	if ctx.Err() != nil {
		msgs = append(msgs, context.Cause(ctx).Error())
	}
	if eerr != nil && cerr == nil {
		msgs = append(msgs, fmt.Sprintf("export: %v: %s", eerr, strings.TrimSpace(expErr.b.String())))
	}
	if ierr != nil {
		msgs = append(msgs, fmt.Sprintf("import: %v: %s", ierr, strings.TrimSpace(impErr.b.String())))
	}
	if len(msgs) == 0 && cerr != nil {
		msgs = append(msgs, "copying: "+cerr.Error())
	}
	if len(msgs) > 0 {
		return n, errors.New(strings.Join(msgs, "; "))
	}
	return n, nil
}
