package core

// Moving an app between two whole servers. Each is a process of its own, with its own files and stand-ins for systemd
// and restic, so a test can kill either one at any moment and start it again. The stand-in for systemd honours the
// conditions nook writes, starts what's enabled when the "server" starts, and notes each time an app runs on both.

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/rpc"
)

const (
	serverItLeaves, serverItJoins = "srv-1", "srv-2"
	serverFolderEnv               = "NOOK_TEST_SERVER"
	serverIDEnv                   = "NOOK_TEST_SERVER_ID"
	movingUnit                    = "nook-site-blog--web.service"
	movingJob                     = "nook-cron-blog--tidy.timer"
)

// twoServers is the test's side: folder/srv-1 and folder/srv-2 are the servers, folder/repo is the backup repository.
type twoServers struct {
	t       *testing.T
	folder  string
	running map[string]*exec.Cmd
}

func newTwoServers(t *testing.T) *twoServers {
	t.Helper()
	folder, err := os.MkdirTemp("", "nook") // short, for the socket's path
	if err != nil {
		t.Fatal(err)
	}
	w := &twoServers{t: t, folder: folder, running: map[string]*exec.Cmd{}}
	os.MkdirAll(filepath.Join(folder, "repo"), 0o755)
	t.Cleanup(func() {
		for id := range w.running {
			w.kill(id)
		}
		if t.Failed() {
			for _, id := range []string{serverItLeaves, serverItJoins} {
				log, _ := os.ReadFile(filepath.Join(folder, id, "log"))
				t.Logf("%s:\n%s", id, lastLines(string(log), 60))
				calls, _ := os.ReadFile(filepath.Join(folder, id, "dir", "calls"))
				t.Logf("asked of systemd on %s:\n%s", id, lastLines(string(calls), 60))
			}
		}
		os.RemoveAll(folder)
	})
	w.start(serverItLeaves)
	w.start(serverItJoins)
	return w
}

func (w *twoServers) path(id string, parts ...string) string {
	return filepath.Join(append([]string{w.folder, id}, parts...)...)
}

func (w *twoServers) start(id string) {
	w.t.Helper()
	log, err := os.OpenFile(w.mkdir(id, "log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		w.t.Fatal(err)
	}
	defer log.Close()
	server := exec.Command(os.Args[0], "-test.run=^TestAsOneOfTwoServers$", "-test.v")
	server.Env = append(os.Environ(), serverFolderEnv+"="+w.folder, serverIDEnv+"="+id)
	server.Stdout, server.Stderr = log, log
	server.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	os.Remove(w.path(id, "sock"))
	if err := server.Start(); err != nil {
		w.t.Fatal(err)
	}
	w.running[id] = server
	w.until(id+" answers", func() bool {
		c, err := net.Dial("unix", w.path(id, "sock"))
		if err == nil {
			c.Close()
		}
		return err == nil
	})
}

func (w *twoServers) mkdir(id, file string) string {
	os.MkdirAll(w.path(id), 0o755)
	return w.path(id, file)
}

// kill ends a server's nook and everything it started, as systemd does.
func (w *twoServers) kill(id string) {
	if server := w.running[id]; server != nil {
		syscall.Kill(-server.Process.Pid, syscall.SIGKILL)
		server.Wait()
		delete(w.running, id)
	}
}

// reboot is a kill of nook and of everything else, after which systemd starts what's enabled.
func (w *twoServers) reboot(id string) {
	w.t.Helper()
	w.kill(id)
	os.RemoveAll(w.path(id, "root", "run"))
	if out, err := exec.Command(w.path(id, "dir", "systemctl"), "boot").CombinedOutput(); err != nil {
		w.t.Fatalf("%v %s", err, out)
	}
	w.start(id)
}

func (w *twoServers) until(what string, done func() bool) {
	w.t.Helper()
	for deadline := time.Now().Add(waitForTest); !done(); time.Sleep(3 * time.Millisecond) {
		if time.Now().After(deadline) {
			w.t.Fatalf("waited too long until %s. Jobs: %+v", what, w.jobs())
		}
	}
}

func (w *twoServers) ask(id, op string, params map[string]string) (*rpc.Response, error) {
	resp, err := rpc.Call(w.path(id, "sock"), rpc.Request{Op: op, By: "sam", Params: params}, 6*waitForTest)
	if err != nil {
		return nil, err
	}
	if resp.Error != "" {
		return resp, fmt.Errorf("%s", resp.Error)
	}
	if resp.Code != 0 {
		return resp, fmt.Errorf("%s", resp.Out)
	}
	return resp, nil
}

func (w *twoServers) mustAsk(id, op string, params map[string]string) *rpc.Response {
	w.t.Helper()
	resp, err := w.ask(id, op, params)
	if err != nil {
		w.t.Fatalf("%s on %s: %v", op, id, err)
	}
	return resp
}

func (w *twoServers) begin() string {
	w.t.Helper()
	var job AppMoveJob
	json.Unmarshal(w.mustAsk(serverItLeaves, "appMoveStart", map[string]string{"app": "blog", "to": serverItJoins}).Data, &job)
	return job.ID
}

func (w *twoServers) jobs() []AppMoveJob {
	files, _ := filepath.Glob(w.path(serverItLeaves, "root", config.LibDir, "app-moves", "*.json"))
	var jobs []AppMoveJob
	for _, file := range files {
		var job AppMoveJob
		body, _ := os.ReadFile(file)
		if json.Unmarshal(body, &job) == nil {
			jobs = append(jobs, job)
		}
	}
	return jobs
}

func (w *twoServers) job() AppMoveJob {
	if jobs := w.jobs(); len(jobs) == 1 {
		return jobs[0]
	}
	return AppMoveJob{}
}

func (w *twoServers) record(id string) appMoveRecord {
	var record appMoveRecord
	body, _ := os.ReadFile(w.path(id, "root", "etc/nook/app-moves/blog.json"))
	json.Unmarshal(body, &record)
	return record
}

func (w *twoServers) untilJob(state appJobState) {
	w.t.Helper()
	w.until("the move is "+string(state), func() bool { return w.job().State == state })
}

// set makes a switch of the stand-ins, on either server.
func (w *twoServers) set(id, name string)   { os.WriteFile(w.path(id, "dir", name), nil, 0o644) }
func (w *twoServers) unset(id, name string) { os.Remove(w.path(id, "dir", name)) }
func (w *twoServers) has(id, name string) bool {
	return fileExists(w.path(id, "dir", name))
}

func (w *twoServers) runs(id string) bool { return w.has(id, "running-"+movingUnit) }

// blog says whether server id has blog's whole folder and settings.
func (w *twoServers) blog(id string) bool {
	data, _ := os.ReadFile(w.path(id, "root", "srv/nook/blog/data/posts"))
	env, _ := os.ReadFile(w.path(id, "root", "etc/nook/env/blog/site/web.env"))
	return string(data) == "first post\n" && strings.Contains(string(env), "COLOR=")
}

// wantOnly checks that blog runs on one server only, whole, and is gone from the other.
func (w *twoServers) wantOnly(id string) {
	w.t.Helper()
	other := map[string]string{serverItLeaves: serverItJoins, serverItJoins: serverItLeaves}[id]
	w.until("blog runs on "+id, func() bool { return w.runs(id) && w.has(id, "running-"+movingJob) })
	w.until("blog is gone from "+other, func() bool { return !fileExists(w.path(other, "root", "srv/nook/blog")) })
	if !w.blog(id) {
		w.t.Errorf("%s doesn't have all of blog", id)
	}
	if w.runs(other) {
		w.t.Errorf("blog runs on %s too", other)
	}
	for _, server := range []string{serverItLeaves, serverItJoins} {
		left, _ := filepath.Glob(w.path(server, "root", "srv/nook", "blog.before-restore*"))
		staged, _ := filepath.Glob(w.path(server, "root", "srv/nook/.restore/*"))
		if len(left)+len(staged) > 0 {
			w.t.Errorf("an earlier try left its files on %s: %v %v", server, left, staged)
		}
	}
	w.wantNeverBoth()
}

func (w *twoServers) wantNeverBoth() {
	w.t.Helper()
	if both, _ := os.ReadFile(filepath.Join(w.folder, "both")); len(both) > 0 {
		w.t.Errorf("blog ran on both servers at once:\n%s", both)
	}
}

// ---- a server's side ----

// The stand-in for systemd. A unit runs while there's a file running-UNIT. $1 is what's asked.
const systemdForMoves = `cd DIR
echo "$*" >> calls
start() {
  file=ROOT/etc/systemd/system/$1
  condition=$(sed -n 's/^ConditionPathExists=!//p' $file.d/50-nook-held.conf 2>/dev/null)
  rm -f running-$1
  if [ -n "$condition" ] && [ -e "$condition" ]; then return; fi
  [ -e $file ] || return
  touch running-$1
  if [ $1 = ` + movingUnit + ` ] && [ -e FOLDER/PEER/dir/running-$1 ]; then echo "$1 started on ID" >> FOLDER/both; fi
}
case "$*" in
  "show "*caddy.service*) echo Names=caddy.service; echo InvocationID=first-run; echo ActiveState=active;;
  "enable --now "*) touch enabled-$3; start $3;;
  "disable --now "*) rm -f enabled-$3 running-$3;;
  enable\ *) touch enabled-$2;;
  "start --no-block "*) ;;
  start\ nook-*|restart\ nook-*) start $2;;
  stop\ nook-*) [ -e cannot-stop ] && exit 1; rm -f running-$2;;
  boot) rm -f running-*; for unit in enabled-*; do [ -e "$unit" ] && start ${unit#enabled-}; done;;
esac
exit 0`

// The stand-in for restic. A snapshot is a folder in the repository, and hold-backup and hold-restore make it wait.
const resticForMoves = `#!/bin/sh
wait_while() { while [ -e DIR/$1 ]; do touch DIR/waiting-$1; sleep 0.01; done; rm -f DIR/waiting-$1; }
echo "$*" >> DIR/restic-calls
case "$1" in
  version) echo "restic 0.19.1 compiled with go1.24 on linux/amd64";;
  backup)
    for home in "$@"; do :; done
    wait_while hold-backup
    [ -e DIR/no-space ] && { echo "no space" >&2; exit 1; }
    id=$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')
    cp -a "$home" FOLDER/repo/.$id && mv FOLDER/repo/.$id FOLDER/repo/$id
    echo "{\"message_type\":\"summary\",\"snapshot_id\":\"$id\"}"
    [ -e DIR/some-unreadable ] && { echo "couldn't read a file" >&2; exit 3; };;
  restore)
    for home in "$@"; do :; done
    mkdir -p "$8$(dirname "$home")" && cp -a FOLDER/repo/$2 "$8$home"
    wait_while hold-restore
    [ -e DIR/restore-fails ] && { echo "couldn't read the repository" >&2; exit 1; };;
esac
exit 0
`

// TestAsOneOfTwoServers isn't a test: it's what newTwoServers starts for each server.
func TestAsOneOfTwoServers(t *testing.T) {
	folder, id := os.Getenv(serverFolderEnv), os.Getenv(serverIDEnv)
	if folder == "" {
		t.Skip("only for the tests that need two servers")
	}
	home := filepath.Join(folder, id)
	peer := map[string]string{serverItLeaves: serverItJoins, serverItJoins: serverItLeaves}[id]
	root, dir := filepath.Join(home, "root"), filepath.Join(home, "dir")
	os.MkdirAll(dir, 0o755)
	fill := strings.NewReplacer("FOLDER", folder, "ROOT", root, "PEER", peer, "DIR", dir, "ID", id).Replace

	seeded := filepath.Join(dir, "seeded")
	server := newTestServerAt(t, root, dir)
	os.WriteFile(filepath.Join(dir, "caddy"), []byte("#!/bin/sh\n[ \"$1\" = version ] && echo v2.6.2\nexit 0\n"), 0o755)
	server.script("systemctl", fill(systemdForMoves))
	fakeResticAt(t, dir)
	os.WriteFile(resticBin, []byte(fill(resticForMoves)), 0o755)
	os.WriteFile(backupEnv, []byte("BACKUP_REPO=s3:https://r2.example/b/nook\nAWS_ACCESS_KEY_ID=K\nAWS_SECRET_ACCESS_KEY=S\nRESTIC_PASSWORD=pw\n"), 0o644)
	os.WriteFile(serverIDFile, []byte(id+"\n"), 0o644)
	restoreAddUser = func(string, int, int) (int, int, error) { return os.Getuid(), os.Getgid(), nil }
	updateWorks = func(app, site string, _ CatalogApp) error {
		for fileExists(filepath.Join(dir, "hold-check")) {
			os.WriteFile(filepath.Join(dir, "waiting-hold-check"), nil, 0o644)
			time.Sleep(5 * time.Millisecond)
		}
		if fileExists(filepath.Join(dir, "does-not-work")) {
			return fmt.Errorf("%s doesn't answer", site)
		}
		return nil
	}
	appMoveAnswerWithin, appMoveAskAgain, appMoveAskAgainAtMost = 30*time.Millisecond, 10*time.Millisecond, 50*time.Millisecond
	askAppMoveServer = func(to string, j AppMoveJob, ask AppMoveAsk) (AppMoveAnswer, error) {
		if to == id {
			return sendAppMoveStep(to, j, ask)
		}
		return askPeer(folder, root, to, j, ask)
	}

	if id == serverItLeaves && !fileExists(seeded) {
		server.app("blog")
		server.write(filepath.Join(config.AppsDir, "blog", "data", "posts"), "first post\n")
		server.deploy("blog", "web", "run", programBody)
		server.deploy("blog", "tidy", "run", programBody, "nook.json", `{"kind": "cron", "schedule": "daily"}`)
		if err := New(io.Discard).EnvApply("blog", Scope{"site", "web"}, map[string]string{"COLOR": "green"}, nil, false); err != nil {
			t.Fatal(err)
		}
		server.mustSync("blog")
		os.WriteFile(seeded, nil, 0o644)
	}
	if _, err := newSiteWatcher(func(app string) error { return New(os.Stdout).Sync(app) }); err != nil {
		t.Fatal(err)
	}
	(&Host{Out: os.Stdout}).recoverMove()
	recoverAppMoves()
	recoverMigrations()

	listener, err := net.Listen("unix", filepath.Join(home, "sock"))
	if err != nil {
		t.Fatal(err)
	}
	for {
		c, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			defer c.Close()
			if req, err := rpc.ReadRequest(c); err == nil {
				json.NewEncoder(c).Encode(Dispatch(req))
			}
		}()
	}
}

// askPeer stands in for the link: the other server's socket. Its files are in another folder, so paths change on the
// way. A file called lose-answers has every other answer get lost, after the step was done.
func askPeer(folder, root, to string, j AppMoveJob, ask AppMoveAsk) (AppMoveAnswer, error) {
	req := rpc.Request{Op: "appMoveStep", By: j.By + "@" + serverID(), Params: map[string]string{"app": j.App, "id": j.ID, "step": ask.Step, "other": ask.Other, "repo": ask.Repo}}
	if ask.Bundle != nil {
		bundle, _ := json.Marshal(ask.Bundle)
		req.Set = map[string]string{"bundle": strings.ReplaceAll(string(bundle), root, filepath.Join(folder, to, "root"))}
	}
	if fileExists(filepath.Join(folder, "no-link")) {
		return AppMoveAnswer{}, fmt.Errorf("couldn't reach %s", to)
	}
	resp, err := rpc.Call(filepath.Join(folder, to, "sock"), req, time.Minute)
	if err != nil {
		return AppMoveAnswer{}, err
	}
	if resp.Error != "" {
		return AppMoveAnswer{}, fmt.Errorf("%s", resp.Error)
	}
	if fileExists(filepath.Join(folder, "lose-answers")) && rand.Intn(2) == 0 {
		return AppMoveAnswer{}, fmt.Errorf("the connection to %s broke", to)
	}
	var answer AppMoveAnswer
	return answer, json.Unmarshal(resp.Data, &answer)
}

// ---- the tests ----

func TestAppMoves(t *testing.T) {
	w := newTwoServers(t)
	w.begin()
	w.untilJob(jobMoved)
	w.wantOnly(serverItJoins)
	job := w.job()
	if job.Problem != "" || job.Kept != "" || job.Token == "" {
		t.Errorf("job: %+v", job)
	}
	var tokens TokenListView
	json.Unmarshal(w.mustAsk(serverItJoins, "tokenList", map[string]string{"app": "blog"}).Data, &tokens)
	if len(tokens.Tokens) != 1 || !strings.HasPrefix(hashToken(job.Token), tokens.Tokens[0].ID) {
		t.Errorf("the token in the job isn't the app's: %+v", tokens)
	}
	w.mustAsk(serverItLeaves, "appMovePutAway", map[string]string{"id": job.ID})
	if len(w.jobs()) > 0 {
		t.Error("the token is still on the disk")
	}
}

// G2: each step takes far longer than an answer may. (An answer's limit is 30 ms here.)
func TestAppMoveThatTakesLong(t *testing.T) {
	const long = 200 * time.Millisecond
	w := newTwoServers(t)
	w.set(serverItLeaves, "hold-backup")
	w.set(serverItJoins, "hold-restore")
	w.set(serverItJoins, "hold-check")
	w.begin()
	for id, hold := range map[string]string{serverItLeaves: "hold-backup"} {
		w.until(hold, func() bool { return w.has(id, "waiting-"+hold) })
		time.Sleep(long)
		if w.runs(serverItLeaves) || w.job().State != jobLeaving || w.job().Problem != "" {
			t.Fatalf("a long backup: %+v", w.job())
		}
		w.unset(id, hold)
	}
	for _, step := range []struct {
		hold  string
		state appJobState
	}{{"hold-restore", jobArriving}, {"hold-check", jobStarting}} {
		w.until(step.hold, func() bool { return w.has(serverItJoins, "waiting-"+step.hold) })
		time.Sleep(long)
		if w.runs(serverItLeaves) || !w.blog(serverItLeaves) || w.job().State != step.state || w.job().Problem != "" {
			t.Fatalf("%s: %+v", step.hold, w.job())
		}
		w.unset(serverItJoins, step.hold)
	}
	w.untilJob(jobMoved)
	w.wantOnly(serverItJoins)
}

// G2: the app is only deleted here when it works there.
func TestAppThatDoesNotWorkThereGoesBack(t *testing.T) {
	for _, problem := range []struct{ server, name, why string }{
		{serverItLeaves, "no-space", "no space"},
		{serverItLeaves, "some-unreadable", "couldn't read a file"},
		{serverItLeaves, "cannot-stop", "couldn't stop"},
		{serverItJoins, "restore-fails", "couldn't read the repository"},
		{serverItJoins, "does-not-work", "web doesn't answer"},
	} {
		t.Run(problem.name, func(t *testing.T) {
			w := newTwoServers(t)
			w.set(problem.server, problem.name)
			w.begin()
			w.untilJob(jobStayed)
			w.unset(problem.server, problem.name)
			w.wantOnly(serverItLeaves)
			if job := w.job(); !strings.Contains(job.Why, problem.why) || job.Problem != "" {
				t.Errorf("job: %+v", job)
			}
			w.mustAsk(serverItLeaves, "appMovePutAway", map[string]string{"id": w.job().ID})
			w.until("the new server has tidied up", func() bool { return w.record(serverItJoins).State.over() })
			w.begin() // and it can be tried again
			w.untilJob(jobMoved)
			w.wantOnly(serverItJoins)
		})
	}
}

func TestAppMoveWithLostAnswers(t *testing.T) {
	w := newTwoServers(t)
	os.WriteFile(filepath.Join(w.folder, "lose-answers"), nil, 0o644)
	for {
		if _, err := w.ask(serverItLeaves, "appMoveStart", map[string]string{"app": "blog", "to": serverItJoins}); err == nil {
			break
		}
	}
	w.untilJob(jobMoved)
	w.wantOnly(serverItJoins)
}

// Each server's nook, or the whole server, stops at each step and comes back.
func TestAppMoveGoesOnAfterARestart(t *testing.T) {
	stops := map[string]struct{ holdAt, hold string }{
		"backing up": {serverItLeaves, "hold-backup"},
		"restoring":  {serverItJoins, "hold-restore"},
		"checking":   {serverItJoins, "hold-check"},
	}
	for name, stop := range stops {
		for _, server := range []string{serverItLeaves, serverItJoins} {
			for how, restart := range map[string]func(*twoServers){
				"nook":       func(w *twoServers) { w.kill(server); w.start(server) },
				"the server": func(w *twoServers) { w.reboot(server) },
			} {
				t.Run(name+", "+how+" on "+server, func(t *testing.T) {
					w := newTwoServers(t)
					w.set(stop.holdAt, stop.hold)
					w.begin()
					w.until(stop.hold, func() bool { return w.has(stop.holdAt, "waiting-"+stop.hold) })
					restart(w)
					if w.runs(serverItLeaves) {
						t.Error("blog started on the old server")
					}
					w.unset(stop.holdAt, stop.hold)
					w.untilJob(jobMoved)
					w.wantOnly(serverItJoins)
				})
			}
		}
	}
}

func TestAppMoveWhileTheLinkIsDown(t *testing.T) {
	w := newTwoServers(t)
	w.set(serverItJoins, "hold-restore")
	w.begin()
	w.until("it's restoring", func() bool { return w.has(serverItJoins, "waiting-hold-restore") })
	link := filepath.Join(w.folder, "no-link")
	os.WriteFile(link, nil, 0o644)
	w.until("the job says so", func() bool { return strings.Contains(w.job().Problem, "couldn't reach") })
	w.unset(serverItJoins, "hold-restore")
	if w.job().State != jobArriving || w.runs(serverItLeaves) || w.runs(serverItJoins) {
		t.Errorf("no answer was taken for one: %+v", w.job())
	}

	// a person calls it off: the new server can't have started it, but nobody can tell it so
	w.mustAsk(serverItLeaves, "appMoveCallOff", map[string]string{"id": w.job().ID})
	w.until("it waits to tell the new server", func() bool { return w.job().State == jobCallingOff && w.job().Problem != "" })
	// they don't want to wait: the old server knows that it hasn't given blog up
	w.mustAsk(serverItLeaves, "appMoveByHand", map[string]string{"app": "blog", "do": "start"})
	w.until("blog runs here", func() bool { return w.runs(serverItLeaves) })
	os.Remove(link)
	w.untilJob(jobStayed)
	w.wantOnly(serverItLeaves)
}

func TestAppMoveCalledOff(t *testing.T) {
	for name, at := range map[string]struct{ server, hold string }{
		"backing up": {serverItLeaves, "hold-backup"},
		"restoring":  {serverItJoins, "hold-restore"},
		"checking":   {serverItJoins, "hold-check"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newTwoServers(t)
			w.set(at.server, at.hold)
			id := w.begin()
			w.until(at.hold, func() bool { return w.has(at.server, "waiting-"+at.hold) })
			w.mustAsk(serverItLeaves, "appMoveCallOff", map[string]string{"id": id})
			// it doesn't wait for the work that's going
			if at.hold != "hold-check" { // there it runs on the new server, and has to stop first
				w.untilJob(jobStayed)
			} else {
				w.untilJob(jobCallingOff)
				if w.runs(serverItLeaves) {
					t.Error("started it before the new server stopped it")
				}
			}
			w.unset(at.server, at.hold)
			w.untilJob(jobStayed)
			w.until("the new server is done", func() bool { return w.record(serverItJoins).State.over() })
			w.wantOnly(serverItLeaves)
		})
	}
	t.Run("after it moved", func(t *testing.T) {
		w := newTwoServers(t)
		id := w.begin()
		w.untilJob(jobMoved)
		if _, err := w.ask(serverItLeaves, "appMoveCallOff", map[string]string{"id": id}); err == nil {
			t.Error("called off")
		}
		w.wantOnly(serverItJoins)
	})
}

// Kills at random moments, for whatever the tests above didn't think of.
func TestAppMoveWithKillsAtRandom(t *testing.T) {
	const rounds, kills, longestWait = 8, 5, 120 * time.Millisecond
	for round := range rounds {
		t.Run(fmt.Sprint(round), func(t *testing.T) {
			t.Parallel()
			w := newTwoServers(t)
			id := w.begin()
			for kill := range kills {
				time.Sleep(time.Duration(rand.Int63n(int64(longestWait))))
				server := []string{serverItLeaves, serverItJoins}[rand.Intn(2)]
				if rand.Intn(2) == 0 {
					w.kill(server)
					w.start(server)
				} else {
					w.reboot(server)
				}
				if round%2 == 1 && kill == kills/2 {
					w.ask(serverItLeaves, "appMoveCallOff", map[string]string{"id": id}) // refused when it runs there
				}
			}
			w.until("it's over", func() bool { return w.job().State.Ended() })
			if w.job().State == jobMoved {
				w.wantOnly(serverItJoins)
			} else {
				w.wantOnly(serverItLeaves)
			}
		})
	}
}
