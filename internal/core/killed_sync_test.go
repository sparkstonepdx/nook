package core

// A sync that's killed, at each moment it asks systemd or the firewall for something. The sync is a process of its own,
// and the stand-ins count what it asks and kill it at the one the test names. The stand-in for systemd keeps what it has
// loaded, enabled and running, so a test can tell whether the services are in step with the files in the end.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/publishing"
)

const (
	killedRootEnv, killedDirEnv, killedAppEnv = "NOOK_TEST_SYNC_ROOT", "NOOK_TEST_SYNC_DIR", "NOOK_TEST_SYNC_APP"

	nookDies      = "nook\n"      // nook-admin sync does, with what it asked for not done
	nookDiesAfter = "after\n"     // with what it asked for done
	systemctlDies = "systemctl\n" // only the systemctl it runs does, a moment before nook itself
)

const countCalls = `[ -e DIR/who-dies ] && read who < DIR/who-dies
case "$who ${0##*/} $*" in "systemctl nft "*|*" show "*|*" caddy") counts=no;; *) counts=yes;; esac
if [ -e DIR/kill-at ] && [ $counts = yes ]; then
  read at < DIR/kill-at; asked=0; [ -e DIR/asked ] && read asked < DIR/asked
  asked=$((asked + 1)); echo $asked > DIR/asked
  if [ $asked -eq $at ]; then
    echo "${0##*/} $*" > DIR/killed-at
    case $who in
      nook) kill -9 $PPID; exit 1;;
      after) trap "kill -9 $PPID" EXIT;;
      systemctl) kill -9 $$;;
    esac
  fi
fi
`

// What a service runs with: its unit as systemd has loaded it, its settings, its files, and its runtime.
const systemdThatRemembers = `echo "$*" >> DIR/calls
start() {
  site=${1#nook-site-}; site=${site%.service}; app=${site%%--*}; site=${site#*--}
  mkdir -p DIR/running
  cat DIR/loaded/$1 ENV/$app.user.env APPS/$app/sites/$site/run STATE/*.runtime > DIR/running/$1 2>/dev/null
}
case "$*" in
  "show "*caddy.service*) echo Names=caddy.service; echo InvocationID=first-run; echo ActiveState=active;;
  daemon-reload) rm -rf DIR/loaded; cp -r UNITS DIR/loaded;;
  "enable "*) mkdir -p DIR/enabled; touch DIR/enabled/$2;;
  "disable --now "*) rm -f DIR/enabled/$3 DIR/running/$3;;
  "stop "*) rm -f DIR/running/$2;;
  "start --no-block "*) touch DIR/ran-$3;;
  "restart nook-"*) start $2;;
esac
exit 0`

type killedSync struct {
	*testServer
	root string
}

func newKilledSync(t *testing.T) *killedSync {
	k := &killedSync{root: t.TempDir()}
	k.testServer = newTestServerAt(t, k.root, t.TempDir())
	fill := strings.NewReplacer("DIR", k.dir, "ENV", config.EnvDir, "APPS", config.AppsDir, "STATE", config.StateDir, "UNITS", config.UnitsDir).Replace
	k.script("systemctl", fill(countCalls+systemdThatRemembers))
	k.script("nft", fill(countCalls+`cp "$2" DIR/rules`))
	return k
}

// TestAsASyncToBeKilled isn't a test: it's the process that syncUntil starts.
func TestAsASyncToBeKilled(t *testing.T) {
	root, dir := os.Getenv(killedRootEnv), os.Getenv(killedDirEnv)
	if root == "" {
		t.Skip("only for the tests that kill a sync")
	}
	builtNook.once.Do(func() { builtNook.body, builtNook.err = os.ReadFile(filepath.Join(root, config.AppBin)) })
	saved := map[string][]byte{}
	for _, name := range []string{"systemctl", "nft"} {
		saved[name], _ = os.ReadFile(filepath.Join(dir, name))
	}
	server := newTestServerAt(t, root, dir)
	for name, body := range saved {
		os.WriteFile(filepath.Join(dir, name), body, 0o755)
	}
	if out, err := server.sync(os.Getenv(killedAppEnv)); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// syncUntil runs a sync that's killed the nth time it asks for something. "" when it doesn't ask that often.
func (k *killedSync) syncUntil(app string, nth int, who string) (killedAt string) {
	k.t.Helper()
	k.set("who-dies", who)
	k.set("kill-at", strconv.Itoa(nth)+"\n")
	sync := exec.Command(os.Args[0], "-test.run=^TestAsASyncToBeKilled$")
	sync.Env = append(os.Environ(), killedRootEnv+"="+k.root, killedDirEnv+"="+k.dir, killedAppEnv+"="+app)
	out, err := sync.CombinedOutput()
	at, _ := os.ReadFile(filepath.Join(k.dir, "killed-at"))
	for _, name := range []string{"kill-at", "asked", "killed-at"} {
		os.Remove(filepath.Join(k.dir, name))
	}
	if err != nil && len(at) == 0 {
		k.t.Fatalf("%v\n%s", err, out)
	}
	return strings.TrimSpace(string(at))
}

// asNookStarts does what the helper does for each app when it starts.
func (k *killedSync) asNookStarts() {
	k.t.Helper()
	for _, app := range Apps() {
		if publishingBehind(app) {
			k.mustSync(app)
		}
	}
}

func (k *killedSync) names(folder string) []string {
	entries, _ := os.ReadDir(filepath.Join(k.dir, folder))
	var names []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "nook-") {
			names = append(names, entry.Name())
		}
	}
	return names
}

// outOfStep says what systemd, the firewall and the web server's folder don't have as the files say.
func (k *killedSync) outOfStep() error {
	var wrong []error
	say := func(format string, a ...any) { wrong = append(wrong, fmt.Errorf(format, a...)) }
	read := func(path string) string { content, _ := os.ReadFile(path); return string(content) }
	files, _ := filepath.Glob(filepath.Join(config.UnitsDir, "nook-*"))
	written := map[string]bool{}
	for _, file := range files {
		unit := filepath.Base(file)
		written[unit] = true
		if read(filepath.Join(k.dir, "loaded", unit)) != read(file) {
			say("systemd hasn't loaded %s", unit)
		}
		if strings.HasPrefix(unit, "nook-cron-") && strings.HasSuffix(unit, ".service") {
			continue
		}
		if !fileExists(filepath.Join(k.dir, "enabled", unit)) {
			say("%s doesn't start with the server", unit)
		}
		now := read(file)
		if app, site, isSite := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(unit, "nook-site-"), ".service"), "--"); isSite && strings.HasSuffix(unit, ".service") {
			now += read(filepath.Join(config.EnvDir, app+".user.env")) + read(filepath.Join(config.AppsDir, app, "sites", site, "run"))
		}
		runtimes, _ := filepath.Glob(filepath.Join(config.StateDir, "*.runtime"))
		for _, runtime := range runtimes {
			now += read(runtime)
		}
		if running := read(filepath.Join(k.dir, "running", unit)); running != now {
			say("%s runs with something older (%d bytes, not %d)", unit, len(running), len(now))
		}
	}
	for _, folder := range []string{"loaded", "enabled", "running"} {
		for _, unit := range k.names(folder) {
			if !written[unit] {
				say("%s is still %s", unit, folder)
			}
		}
	}
	for _, port := range readPorts() {
		if !strings.Contains(read(filepath.Join(k.dir, "rules")), fmt.Sprintf("%d . ", port.Port)) {
			say("the firewall doesn't know %s's port", port.Site)
		}
	}
	for _, app := range Apps() {
		record, _ := publishing.Read(app)
		for _, site := range SiteNames(app) {
			if state := record.Sites[site].State; state != publishing.Live {
				say("%s/%s is %s", app, site, state)
			}
			if fileExists(filepath.Join(config.AppsDir, app, "sites", site, "index.html")) && !fileExists(filepath.Join(config.WWWDir, app, site, "index.html")) {
				say("%s/%s has no files to serve", app, site)
			}
		}
	}
	return errors.Join(wrong...)
}

// asked is what nook asked systemd to change.
func (k *killedSync) asked() int {
	log, _ := os.ReadFile(filepath.Join(k.dir, "calls"))
	n := 0
	for _, call := range strings.Split(strings.TrimSpace(string(log)), "\n") {
		if !strings.HasPrefix(call, "show ") && !strings.HasSuffix(call, " caddy") {
			n++
		}
	}
	return n
}

const (
	serviceManifest = `{"kind": "service"}`
	dailyJob        = `{"kind": "cron", "schedule": "daily"}`
	runtimeManifest = `{"kind": "runtime", "provides": {"php": {"version": "8"}}}`
)

func inSites(parts ...string) string {
	return filepath.Join(append([]string{config.AppsDir, "wren", "sites"}, parts...)...)
}

func TestAKilledSyncIsFinishedByTheNext(t *testing.T) {
	for _, cell := range []struct {
		name           string
		before, change func(k *killedSync)
		ran            string // a unit that has to have run
	}{
		{name: "a new site", change: func(k *killedSync) { k.deploy("wren", "api", "run", "one") }},
		{
			name:   "a new version, with the same unit",
			before: func(k *killedSync) { k.deploy("wren", "api", "run", "one") },
			change: func(k *killedSync) { k.deploy("wren", "api", "run", "two") },
		},
		{
			name:   "a new version of a service",
			before: func(k *killedSync) { k.deploy("wren", "queue", "run", "one", "nook.json", serviceManifest) },
			change: func(k *killedSync) { k.deploy("wren", "queue", "run", "two", "nook.json", serviceManifest) },
		},
		{
			name:   "another unit, with the same version",
			before: func(k *killedSync) { k.deploy("wren", "api", "run", "one") },
			change: func(k *killedSync) { k.write(inSites("api", "nook.json"), `{"health": "/ok"}`) },
		},
		{
			name: "the app's own settings",
			before: func(k *killedSync) {
				k.deploy("wren", "api", "run", "one")
				k.deploy("wren", "queue", "run", "one", "nook.json", serviceManifest)
			},
			change: func(k *killedSync) { k.write(filepath.Join(config.AppsDir, "wren", "secrets.env"), "COLOR=green\n") },
		},
		{
			name:   "a restart that was asked for",
			before: func(k *killedSync) { k.deploy("wren", "api", "run", "one") },
			change: func(k *killedSync) {
				os.Remove(filepath.Join(k.dir, "running", UnitName("wren", "api"))) // so that only a restart brings it back
				k.write(inSites(".restart-api"), "")
			},
		},
		{name: "a new job", change: func(k *killedSync) { k.deploy("wren", "tidy", "run", "one", "nook.json", dailyJob) }},
		{
			name:   "another schedule",
			before: func(k *killedSync) { k.deploy("wren", "tidy", "run", "one", "nook.json", dailyJob) },
			change: func(k *killedSync) { k.write(inSites("tidy", "nook.json"), `{"kind": "cron", "schedule": "hourly"}`) },
		},
		{
			name:   "a job that was asked to run now",
			before: func(k *killedSync) { k.deploy("wren", "tidy", "run", "one", "nook.json", dailyJob) },
			change: func(k *killedSync) { k.write(inSites(".restart-tidy"), "") },
			ran:    "nook-cron-wren--tidy.service",
		},
		{
			name: "a runtime, for another app and its own",
			before: func(k *killedSync) {
				k.app("robin")
				k.deploy("robin", "shop", "run", "one")
				k.deploy("wren", "api", "run", "one")
				k.deploy("wren", "php", "nook.json", runtimeManifest)
				writeBindings([]Binding{{App: "robin", Interface: "php", Provider: "app:wren/php"}, {App: "wren", Interface: "php", Provider: "app:wren/php"}})
			},
			change: func(k *killedSync) { k.deploy("wren", "php", "nook.json", runtimeManifest, "php", "new") },
		},
		{
			name:   "a site that's gone",
			before: func(k *killedSync) { k.deploy("wren", "api", "run", "one") },
			change: func(k *killedSync) { os.RemoveAll(inSites("api")) },
		},
		{
			name:   "a job that's gone",
			before: func(k *killedSync) { k.deploy("wren", "tidy", "run", "one", "nook.json", dailyJob) },
			change: func(k *killedSync) { os.RemoveAll(inSites("tidy")) },
		},
		{
			name:   "a site that no longer runs",
			before: func(k *killedSync) { k.deploy("wren", "blog", "run", "one") },
			change: func(k *killedSync) { k.deploy("wren", "blog", "index.html", "hi") },
		},
		{
			name:   "a site that became a job",
			before: func(k *killedSync) { k.deploy("wren", "tidy", "run", "one") },
			change: func(k *killedSync) { k.deploy("wren", "tidy", "run", "one", "nook.json", dailyJob) },
		},
		{
			name:   "a job that became a site",
			before: func(k *killedSync) { k.deploy("wren", "tidy", "run", "one", "nook.json", dailyJob) },
			change: func(k *killedSync) { k.deploy("wren", "tidy", "run", "one") },
		},
	} {
		t.Run(cell.name, func(t *testing.T) {
			prepare := func(k *killedSync) {
				k.app("wren")
				if cell.before != nil {
					cell.before(k)
					for range 2 { // the second for what depends on another app
						if err := New(io.Discard).SyncAll(); err != nil {
							t.Fatal(err)
						}
					}
				}
				if err := k.outOfStep(); err != nil {
					t.Fatalf("before the change: %v", err)
				}
				cell.change(k)
			}
			killAtEach(t, []string{nookDies, systemctlDies}, prepare, func(k *killedSync) {
				k.asNookStarts()
				if err := k.outOfStep(); err != nil {
					k.t.Errorf("after nook started again:\n%v", err)
				}
				if cell.ran != "" && !fileExists(filepath.Join(k.dir, "ran-"+cell.ran)) {
					k.t.Errorf("%s never ran", cell.ran)
				}
				k.mustSync("wren")
				before := k.asked()
				k.asNookStarts()
				k.mustSync("wren")
				if n := k.asked() - before; n > 0 {
					k.t.Errorf("%d more things asked of systemd once all was done", n)
				}
			})
		})
	}
}

// killAtEach prepares a server, kills wren's sync the first time it asks for something, and checks what happens then.
// And again on a new server, for each other time.
func killAtEach(t *testing.T, whoDies []string, prepare, check func(k *killedSync)) {
	for _, who := range whoDies {
		killedAt := "the start"
		for nth := 1; killedAt != ""; nth++ {
			t.Run(fmt.Sprintf("%s %d", strings.TrimSpace(who), nth), func(t *testing.T) {
				k := newKilledSync(t)
				prepare(k)
				killedAt = k.syncUntil("wren", nth, who)
				t.Logf("killed at %q", killedAt)
				check(k)
			})
		}
	}
}

func TestTheHelperFinishesAKilledSyncAsItStarts(t *testing.T) {
	k := newKilledSync(t)
	k.app("wren")
	k.deploy("wren", "api", "run", "one")
	k.mustSync("wren")
	k.write(inSites("api", "nook.json"), `{"health": "/ok"}`)
	if killedAt := k.syncUntil("wren", 1, nookDies); killedAt != "systemctl daemon-reload" {
		t.Fatalf("killed at %q", killedAt)
	}
	if status := k.state("wren", "api"); status.State != publishing.Live {
		t.Fatalf("the version is the same, so nothing else says that there's work left: %+v", status)
	}
	runs := watchWith(t, k.testServer)
	runs.expect(t, "wren")
	runs.goOn <- nil
	if err := k.outOfStep(); err != nil {
		t.Error(err)
	}
}

// An app that's on hold isn't started by work that was left, and is when the hold ends.
func TestWorkThatWasLeftWaitsForTheHoldToEnd(t *testing.T) {
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	quiet := func() *Host { return New(io.Discard) }
	holds := map[string]struct{ begin, end func(t *testing.T) }{
		"restored": {func(*testing.T) { stopWatching("wren") }, func(*testing.T) { watchAgain("wren") }},
		"backed up": {
			func(t *testing.T) {
				if !freezeApp("wren") {
					t.Fatal("not paused")
				}
			},
			func(*testing.T) { thawApp("wren") },
		},
		"on a server that moves": {
			func(t *testing.T) { must(t, saveMoveState(moveStopped)) },
			func(t *testing.T) { must(t, quiet().MoveResume(false)) },
		},
		"moving to another server": {
			func(t *testing.T) {
				must(t, quiet().stopAndHold("wren"))
				must(t, saveAppMove(appMoveRecord{ID: "one", App: "wren", State: appStopped}))
			},
			func(t *testing.T) {
				must(t, saveAppMove(appMoveRecord{ID: "one", App: "wren", State: appReturning}))
				must(t, quiet().startHeld("wren"))
			},
		},
		"moving its data": {
			func(t *testing.T) {
				must(t, quiet().stopAndHold("wren"))
				must(t, saveMigration(Migration{App: "wren", State: dataCopying}))
			},
			func(t *testing.T) {
				must(t, saveMigration(Migration{App: "wren", State: dataStarting}))
				must(t, quiet().startHeld("wren"))
			},
		},
	}
	itsOwn := func(k *killedSync, begin func()) {
		k.write(inSites("api", "nook.json"), `{"health": "/ok"}`)
		if killedAt := k.syncUntil("wren", 1, nookDies); killedAt != "systemctl daemon-reload" {
			k.t.Fatalf("killed at %q", killedAt)
		}
		begin()
	}
	aRuntimeItsBoundTo := func(k *killedSync, begin func()) {
		begin()
		k.deploy("robin", "php", "nook.json", runtimeManifest, "php", "new")
		k.sync("robin")
	}
	for name, hold := range holds {
		for what, leave := range map[string]func(*killedSync, func()){"its own": itsOwn, "a runtime it's bound to": aRuntimeItsBoundTo} {
			t.Run(name+", "+what, func(t *testing.T) {
				k := newKilledSync(t)
				server := &oneAppServer{testServer: k.testServer, t: t, systemdLog: filepath.Join(k.dir, "calls")}
				k.app("robin")
				k.app("wren")
				k.deploy("robin", "php", "nook.json", runtimeManifest)
				k.deploy("wren", "api", "run", "one")
				writeBindings([]Binding{{App: "wren", Interface: "php", Provider: "app:robin/php"}})
				k.mustSync("robin")
				k.mustSync("wren")
				before := server.starts()
				leave(k, func() { hold.begin(t) })
				quiet().SyncAll()
				watching := server.watchSites()
				server.waitUntil("the watcher rests", watching.resting)
				if n := server.starts() - before; n > 0 {
					t.Errorf("started %d times while it's on hold", n)
				}
				hold.end(t)
				server.waitUntil("wren runs what it should", func() bool { return k.outOfStep() == nil && !publishingBehind("wren") })
			})
		}
	}
}

// nook is killed as it takes a service or a job away, and then it's wanted again as it was.
func TestAHalfRemovedServiceIsStartedAgain(t *testing.T) {
	var allowed []byte
	aside := func() string { return inSites("..", "tidy") }
	for name, cell := range map[string]struct{ remove, putBack func(k *killedSync) }{
		"service": {
			func(k *killedSync) {
				allowed, _ = os.ReadFile(config.GrantsFile)
				k.write(config.GrantsFile, "")
			},
			func(k *killedSync) { k.write(config.GrantsFile, string(allowed)) },
		},
		"job": {
			func(k *killedSync) { os.Rename(inSites("tidy"), aside()) },
			func(k *killedSync) { os.Rename(aside(), inSites("tidy")) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			killAtEach(t, []string{nookDiesAfter}, func(k *killedSync) {
				k.app("wren")
				k.deploy("wren", "api", "run", "one")
				k.deploy("wren", "tidy", "run", "one", "nook.json", dailyJob)
				k.mustSync("wren")
				cell.remove(k)
			}, func(k *killedSync) {
				cell.putBack(k)
				k.mustSync("wren")
				if err := k.outOfStep(); err != nil {
					k.t.Error(err)
				}
			})
		})
	}
}

// A sync noted the new offer, and was killed before it wrote what the apps that use it see.
func TestAKilledSyncStillTellsAppsOfAnOffer(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.app("robin")
	server.deploy("wren", "queue", "run", "one", "nook.json", `{"kind": "service", "provides": {"queue": {"version": "1", "env": {"QUEUE_URL": "http://127.0.0.1:{port}"}}}}`)
	writeBindings([]Binding{{App: "robin", Interface: "queue", Provider: "app:wren/queue"}})
	server.mustSync("wren")
	seen, _ := os.ReadFile(servicesEnvPath("robin"))
	if !strings.Contains(string(seen), "QUEUE_URL") {
		t.Fatalf("robin sees %q", seen)
	}
	os.Remove(servicesEnvPath("robin"))
	record := filepath.Join(config.PublishDir, "wren.json")
	content, _ := os.ReadFile(record)
	server.write(record, strings.TrimSuffix(string(content), "}")+`,"unfinished":{}}`)
	server.mustSync("wren")
	if again, _ := os.ReadFile(servicesEnvPath("robin")); string(again) != string(seen) {
		t.Fatalf("robin sees %q", again)
	}
}

func TestAnUpdateFromAnOlderNookRestartsNothing(t *testing.T) {
	for name, olderState := range map[string]func(){
		"without publishing records": func() { os.RemoveAll(config.PublishDir) },
		"with them": func() {
			for _, app := range Apps() {
				record, _ := publishing.Read(app)
				content, _ := json.Marshal(map[string]any{"sites": record.Sites, "loaded": record.Loaded, "serving": record.Serving})
				os.WriteFile(filepath.Join(config.PublishDir, app+".json"), content, 0o640)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			k := newKilledSync(t)
			k.app("wren")
			k.app("robin")
			k.write(filepath.Join(config.AppsDir, "wren", "secrets.env"), "COLOR=green\n")
			k.deploy("wren", "api", "run", "one")
			k.deploy("wren", "queue", "run", "one", "nook.json", serviceManifest)
			k.deploy("wren", "tidy", "run", "one", "nook.json", dailyJob)
			k.deploy("wren", "php", "nook.json", runtimeManifest)
			k.deploy("wren", "blog", "index.html", "hi")
			k.deploy("robin", "shop", "run", "one")
			writeBindings([]Binding{{App: "robin", Interface: "php", Provider: "app:wren/php"}})
			k.mustSync("wren")
			k.mustSync("robin")
			versions, _ := filepath.Glob(filepath.Join(config.StateDir, "*.id"))
			for _, path := range versions {
				version, _ := os.ReadFile(path)
				inode, _, _ := strings.Cut(string(version), "-")
				k.write(path, inode)
			}
			olderState()
			before := k.asked()
			k.asNookStarts()
			k.mustSync("wren")
			k.mustSync("robin")
			if n := k.asked() - before; n > 0 {
				log, _ := os.ReadFile(filepath.Join(k.dir, "calls"))
				t.Fatalf("asked systemd for %d things:\n%s", n, lastLines(string(log), n))
			}
		})
	}
}

// systemd's no is an answer: the restart isn't asked for again until something changes.
func TestARestartSystemdRefusesIsOver(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "api", "run", "one")
	restart := "restart " + UnitName("wren", "api")
	stub, _ := os.ReadFile(filepath.Join(server.dir, "systemctl"))
	server.script("systemctl", strings.TrimPrefix(string(stub), "#!/bin/sh\n")+`[ "$1" = restart ] && exit 1; exit 0`)
	server.mustSync("wren")
	server.mustSync("wren")
	if n := server.calls(restart); n != 1 || publishingBehind("wren") {
		t.Fatalf("%d restarts, behind: %v", n, publishingBehind("wren"))
	}
}
