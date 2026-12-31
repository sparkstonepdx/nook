package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/update"
)

// Every state against every event, for an update, an apt app's update and an install. An event that isn't listed
// changes nothing. "ends" are updates that are over.
func TestEveryUpdateStateAndEvent(t *testing.T) {
	const worked, failed, overtaken, warned = "worked", "failed", "overtaken", "warned"
	moves := map[updateState]map[updateEventName]string{
		updatePlacing:      {updateStaged: "swapping", updateNotPlaced: failed, updateRestored: "placing"},
		updateSwapping:     {updateSwapped: "waiting", updateNotPlaced: failed, updateReplaced: overtaken, updateRestored: "placing"},
		updateWaiting:      {updateLive: "checking", updateNotLive: "placingBack", updateReplaced: overtaken, updateRestored: "placing"},
		updateChecking:     {updatePassed: worked, updateUnhealthy: "placingBack", updateReplaced: overtaken, updateRestored: "placing"},
		updatePlacingBack:  {updateStaged: "swappingBack", updateNotPlaced: failed, updateRestored: "placingBack"},
		updateSwappingBack: {updateSwapped: "waitingBack", updateNotPlaced: failed, updateReplaced: overtaken, updateRestored: "placingBack"},
		updateWaitingBack:  {updateLive: failed, updateNotLive: failed, updateReplaced: overtaken, updateRestored: "placingBack"},
	}
	if len(moves) != len(updateStates) {
		t.Fatal("the table misses a state")
	}
	for _, kind := range []struct{ apt, install bool }{{}, {apt: true}, {install: true}} {
		for _, state := range updateStates {
			pending := pendingUpdate{ID: "1", State: state, Apt: kind.apt, Install: kind.install, To: "2.0.0", Package: "new", Previous: "old", Version: "5-5", Before: "4-4"}
			if kind.install && pending.goingBack() {
				continue // an install has nothing to go back to
			}
			for _, name := range updateEvents {
				want, listed := moves[state][name]
				if kind.install && (want == "placingBack" || want == failed) {
					want = warned
				}
				rec := Installed{App: "kettle", Site: "kettle", Version: "1.0.0", Package: "old", Update: &pending}
				after, outcome := rec.afterEvent(updateEvent{name: name, version: "6-6", before: "5-5", why: "because"}, time.Now())
				if rec.Update != &pending || pending.State != state {
					t.Fatalf("%s in %s changed the record it was given", name, state)
				}
				if !listed {
					if outcome != nil || *after.Update != pending {
						t.Errorf("%s in %s: %+v %+v", name, state, after.Update, outcome)
					}
					continue
				}
				got := ""
				switch {
				case outcome == nil:
					got = string(after.Update.State)
				case after.Update != nil:
					t.Errorf("%s in %s: over, and still in the record", name, state)
				case outcome.warning != "":
					got = warned
				case outcome.problem == "" && !(kind.install && name == updateReplaced):
					got = worked
				case name == updateReplaced:
					got = overtaken
				default:
					got = failed
				}
				if got != want {
					t.Errorf("%+v: %s in %s: %s, want %s", kind, name, state, got, want)
				}
				wantVersion := "1.0.0"
				if (got == worked && !kind.install) || (got == failed && kind.apt) {
					wantVersion = "2.0.0"
				}
				if after.Version != wantVersion || (after.Failed == "2.0.0") != (got == failed && !kind.apt || got == overtaken && pending.goingBack()) {
					t.Errorf("%+v: %s in %s left %+v", kind, name, state, after)
				}
			}
		}
	}
}

const programBody = "#!/bin/sh\n"

// offer puts web apps in the official catalog's copy on this server, each with a file that says its version.
func (s *testServer) offer(version string, ids ...string) {
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(programBody)) }))
	s.t.Cleanup(files.Close)
	s.write(config.UpdateEnv, "UPDATE_API="+files.URL+"\n")
	sum := sha256.Sum256([]byte(programBody))
	catalog := Catalog{FetchedAt: time.Now().Format(time.RFC3339), ReadBy: update.Version}
	for _, id := range ids {
		catalog.Apps = append(catalog.Apps, CatalogApp{
			ID: id, Name: id, Version: version, Binary: "program", Files: map[string]string{"run": programBody, "version": version},
			Artifacts: map[string]Artifact{runtime.GOARCH: {URL: files.URL + "/program", SHA256: hex.EncodeToString(sum[:]), Format: "raw"}},
		})
	}
	content, _ := json.Marshal(catalog)
	s.write(filepath.Join(catalogCacheDir(), OfficialCatalog+".json"), string(content))
}

// installed has these apps running 1.0.0, live, with its package saved.
func (s *testServer) installed(apps ...string) {
	s.t.Helper()
	for _, app := range apps {
		s.app(app)
		s.deploy(app, app, "run", programBody, "version", "1.0.0")
		s.mustSync(app)
		u, _ := LookupApp(app)
		rec := Installed{App: app, Catalog: OfficialCatalog, ID: app, Version: "1.0.0", Site: app, Policy: "all"}
		saved, err := previousPackage(u, rec, true)
		if err != nil {
			s.t.Fatal(err)
		}
		rec.Package = saved
		changeInstalled(func(installed map[string]Installed) error { installed[app] = rec; return nil })
	}
}

func (s *testServer) files(app string) string {
	version, _ := os.ReadFile(filepath.Join(config.AppsDir, app, "sites", app, "version"))
	return string(version)
}

// checks replaces the health check with results the test hands out.
func checks(t *testing.T, check func(app string) error) {
	original := healthCheck
	healthCheck = func(app, site string, a CatalogApp) error { return check(app) }
	t.Cleanup(func() { healthCheck = original })
}

func works(string) error { return nil }

var errNotAnswering = errors.New("/healthz answered 500")

func fails(string) error { return errNotAnswering }

// follow runs the helper's part until the test ends.
func (s *testServer) follow() (stop func()) {
	s.t.Helper()
	follower, err := FollowUpdates(io.Discard)
	if err != nil {
		s.t.Fatal(err)
	}
	stop = func() {
		follower.queue.Close()
		<-follower.ended
		for {
			follower.mu.Lock()
			busy := false
			for _, turn := range follower.turns {
				busy = busy || turn != turnResting
			}
			follower.mu.Unlock()
			if !busy {
				return
			}
			runtime.Gosched()
		}
	}
	s.t.Cleanup(stop)
	return stop
}

// reaches waits for the record to say this, waking when it's written.
func (s *testServer) reaches(app, what string, done func(Installed) bool) Installed {
	s.t.Helper()
	limit := time.Now().Add(testLimit)
	for {
		rec := readInstalled()[app]
		if done(rec) {
			return rec
		}
		if time.Now().After(limit) {
			s.t.Fatalf("%s never %s: %+v %+v", app, what, rec, rec.Update)
		}
		time.Sleep(time.Millisecond)
	}
}

func in(state updateState) func(Installed) bool {
	return func(rec Installed) bool { return rec.Update != nil && rec.Update.State == state }
}

func over(rec Installed) bool { return rec.Update == nil }

func (s *testServer) startUpdate(app string) {
	s.t.Helper()
	var out strings.Builder
	if err := New(&out).StoreUpdate(app, false); err != nil {
		s.t.Fatalf("%v\n%s", err, out.String())
	}
}

func jobOf(t *testing.T, app string) StoreJob {
	t.Helper()
	for _, job := range StoreJobs() {
		if job.App == app {
			return job
		}
	}
	t.Fatalf("no job for %s", app)
	return StoreJob{}
}

func TestUpdateIsCheckedHoweverLongItWaits(t *testing.T) {
	server := newTestServer(t)
	server.installed("kettle")
	server.offer("2.0.0", "kettle")
	checked := 0
	checks(t, func(string) error { checked++; return nil })
	server.follow()
	server.startUpdate("kettle")
	server.reaches("kettle", "waited", in(updateWaiting))

	free, err := os.OpenFile(config.LockFile, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if syscall.Flock(int(free.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		t.Error("it holds the server-wide lock while it waits")
	}
	free.Close()
	written, _ := readJob("kettle")
	written.Updated = time.Now().Add(-2 * jobKeep) // nothing has written the job for a long time
	(&job{j: written}).save(true)
	content, _ := json.Marshal(written)
	server.write(jobPath("kettle"), string(content))
	if job := jobOf(t, "kettle"); job.Done || !job.Waiting || job.Step != StepLive || job.To != "2.0.0" {
		t.Errorf("the dashboard should show it in progress: %+v", job)
	}
	if rec := readInstalled()["kettle"]; checked != 0 || rec.Version != "1.0.0" {
		t.Errorf("checked %d times before it was live, on %s", checked, rec.Version)
	}

	server.mustSync("kettle")
	rec := server.reaches("kettle", "ended", over)
	if checked != 1 || rec.Version != "2.0.0" || rec.LastError != "" || server.files("kettle") != "2.0.0" {
		t.Errorf("checked %d times, %+v", checked, rec)
	}
	if job := jobOf(t, "kettle"); !job.Done || job.Error != "" || job.Waiting {
		t.Errorf("%+v", job)
	}
}

func TestFailedCheckGoesBackAndWaitsForThatToo(t *testing.T) {
	server := newTestServer(t)
	server.installed("kettle")
	server.offer("2.0.0", "kettle")
	checks(t, fails)
	server.follow()
	server.startUpdate("kettle")
	server.reaches("kettle", "waited", in(updateWaiting))
	server.mustSync("kettle")
	rec := server.reaches("kettle", "went back", in(updateWaitingBack))
	if rec.LastError != "" || server.files("kettle") != "1.0.0" {
		t.Errorf("%+v, files of %s", rec, server.files("kettle"))
	}
	if job := jobOf(t, "kettle"); job.Done || !job.Waiting || job.Step != StepRollback {
		t.Errorf("going back isn't over yet: %+v", job)
	}
	server.mustSync("kettle")
	rec = server.reaches("kettle", "ended", over)
	if rec.Version != "1.0.0" || rec.Failed != "2.0.0" || !strings.Contains(rec.LastError, "went back to 1.0.0") || !strings.Contains(rec.LastError, errNotAnswering.Error()) {
		t.Errorf("%+v", rec)
	}
	if job := jobOf(t, "kettle"); !job.Done || job.Error != rec.LastError {
		t.Errorf("%+v", job)
	}
	if err := New(io.Discard).StoreCheck(); err != nil {
		t.Log(err) // there's no catalog to refresh from
	}
	if readInstalled()["kettle"].Update != nil {
		t.Error("the nightly check tried it again")
	}
}

func TestVersionThatCannotGoLiveGoesBack(t *testing.T) {
	server := newTestServer(t)
	server.installed("kettle")
	server.offer("2.0.0", "kettle")
	checks(t, func(string) error { t.Error("checked something that isn't live"); return nil })
	server.follow()
	server.startUpdate("kettle")
	server.reaches("kettle", "waited", in(updateWaiting))
	server.set("validate-exit", "1")
	server.sync("kettle")
	server.reaches("kettle", "went back", in(updateWaitingBack))
	server.sync("kettle") // and the old one can't go live either
	rec := server.reaches("kettle", "ended", over)
	if rec.Failed != "2.0.0" || !strings.Contains(rec.LastError, "going back to 1.0.0 didn't work either") {
		t.Errorf("%+v", rec)
	}
}

// The helper restarting, a nook update and a reboot all leave just the saved state. Every state is stopped in, for an
// update that works and one that goes back.
func TestUpdateGoesOnFromTheSavedState(t *testing.T) {
	for name, check := range map[string]func(string) error{"works": works, "goes back": fails} {
		for _, stopIn := range updateStates {
			t.Run(name+", stopped while "+string(stopIn), func(t *testing.T) {
				server := newTestServer(t)
				server.installed("kettle")
				server.offer("2.0.0", "kettle")
				checks(t, check)
				server.startUpdate("kettle")
				host := New(io.Discard)
				for !in(stopIn)(readInstalled()["kettle"]) {
					if !host.updateStep("kettle") {
						if over(readInstalled()["kettle"]) {
							t.Skip("an update that works never goes back")
						}
						server.mustSync("kettle")
					}
				}
				server.follow()
				for !over(readInstalled()["kettle"]) {
					server.mustSync("kettle")
				}
				want := map[string]string{"works": "2.0.0", "goes back": "1.0.0"}[name]
				if rec := readInstalled()["kettle"]; rec.Version != want || server.files("kettle") != want || (rec.Failed != "") != (name == "goes back") {
					t.Errorf("%+v, files of %s, want %s", rec, server.files("kettle"), want)
				}
			})
		}
	}
}

// A crash between putting the folder in place and saving that, and one half way through.
func TestSwapCanBeDoneTwice(t *testing.T) {
	for name, crash := range map[string]func(sites, builds string){
		"done, not saved": nil,
		"the old one moved away": func(sites, builds string) {
			os.Rename(filepath.Join(sites, "kettle"), filepath.Join(sites, ".old-kettle"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := newTestServer(t)
			server.installed("kettle")
			server.offer("2.0.0", "kettle")
			checks(t, works)
			server.startUpdate("kettle")
			host := New(io.Discard)
			host.updateStep("kettle") // unpacked
			pending := *readInstalled()["kettle"].Update
			u, _ := LookupApp("kettle")
			if crash == nil {
				swapPackage(u, "kettle", pending)
			} else {
				crash(filepath.Join(u.Home, "sites"), filepath.Join(u.Home, "builds"))
			}
			host.updateStep("kettle")
			if rec := readInstalled()["kettle"]; !in(updateWaiting)(rec) || server.files("kettle") != "2.0.0" {
				t.Fatalf("%+v, files of %q", rec.Update, server.files("kettle"))
			}
		})
	}
}

// A command ended by a signal, as when the server is out of memory, says nothing about the new version.
func TestKilledStepIsDoneAgain(t *testing.T) {
	server := newTestServer(t)
	server.installed("kettle")
	server.offer("2.0.0", "kettle")
	server.startUpdate("kettle")
	os.Rename(config.AppBin, config.AppBin+".real")
	server.write(config.AppBin, "#!/bin/sh\nmv "+config.AppBin+".real "+config.AppBin+"\nkill -9 $$\n")
	os.Chmod(config.AppBin, 0o755)
	New(io.Discard).updateStep("kettle")
	if rec := readInstalled()["kettle"]; !in(updateSwapping)(rec) {
		t.Errorf("%+v %s", rec.Update, rec.LastError)
	}
}

func TestDeployDuringAnUpdateIsLeftAlone(t *testing.T) {
	for _, during := range []updateState{updateSwapping, updateWaiting, updateChecking, updateSwappingBack, updateWaitingBack} {
		t.Run(string(during), func(t *testing.T) {
			server := newTestServer(t)
			server.installed("kettle")
			server.offer("2.0.0", "kettle")
			deployed := false
			deployNow := func() { server.deploy("kettle", "kettle", "run", programBody, "version", "mine"); deployed = true }
			checks(t, func(string) error {
				if during == updateChecking { // it lands while the check is running, and the check fails
					deployNow()
				}
				return errNotAnswering
			})
			server.startUpdate("kettle")
			host := New(io.Discard)
			for !over(readInstalled()["kettle"]) {
				if during != updateChecking && !deployed && in(during)(readInstalled()["kettle"]) {
					deployNow()
				}
				if !host.updateStep("kettle") {
					server.mustSync("kettle")
				}
			}
			server.mustSync("kettle")
			rec := readInstalled()["kettle"]
			if server.files("kettle") != "mine" {
				t.Fatalf("an old update put %s over a newer deploy", server.files("kettle"))
			}
			wentWrong := during == updateSwappingBack || during == updateWaitingBack
			if rec.Version != "1.0.0" || (rec.Failed == "2.0.0") != wentWrong {
				t.Errorf("%+v", rec)
			}
			if job := jobOf(t, "kettle"); !job.Done || !strings.Contains(job.Error, "Other files were deployed") {
				t.Errorf("%+v", job)
			}
		})
	}
}

func TestOneUpdateAtATime(t *testing.T) {
	server := newTestServer(t)
	server.installed("kettle")
	server.offer("2.0.0", "kettle")
	server.startUpdate("kettle")
	first := *readInstalled()["kettle"].Update
	server.offer("3.0.0", "kettle")
	for _, force := range []bool{false, true} {
		if err := New(io.Discard).StoreUpdate("kettle", force); err == nil || !strings.Contains(err.Error(), "still being updated to 2.0.0") {
			t.Errorf("%v", err)
		}
	}
	if err := beginUpdate("kettle", pendingUpdate{To: "3.0.0"}); err == nil { // both were downloading at once
		t.Error("a second update took the first one's place")
	}
	if now := *readInstalled()["kettle"].Update; now != first {
		t.Errorf("%+v became %+v", first, now)
	}
}

func TestNightlyUpdatesDoNotWaitForEachOther(t *testing.T) {
	server := newTestServer(t)
	server.installed("kettle", "teapot")
	server.offer("2.0.0", "kettle", "teapot")
	checks(t, works)
	server.follow()
	New(io.Discard).StoreCheck() // comes back though neither is live
	server.reaches("kettle", "waited", in(updateWaiting))
	server.reaches("teapot", "waited", in(updateWaiting))
	server.mustSync("teapot")
	if rec := server.reaches("teapot", "ended", over); rec.Version != "2.0.0" {
		t.Errorf("%+v", rec)
	}
	if !in(updateWaiting)(readInstalled()["kettle"]) {
		t.Errorf("%+v", readInstalled()["kettle"])
	}
}

func TestDeletedDuringAnUpdate(t *testing.T) {
	server := newTestServer(t)
	server.installed("kettle")
	server.offer("2.0.0", "kettle")
	server.startUpdate("kettle")
	host := New(io.Discard)
	host.advanceUpdate("kettle")
	old := *readInstalled()["kettle"].Update
	if err := host.Delete("kettle", "kettle"); err != nil {
		t.Fatal(err)
	}
	if host.updateStep("kettle") || len(readInstalled()) != 0 || len(StoreJobs()) != 0 {
		t.Errorf("%+v %+v", readInstalled(), StoreJobs())
	}
	server.installed("kettle") // a new app with the name
	server.startUpdate("kettle")
	if host.moveUpdate("kettle", old, updateEvent{name: updateNotLive, why: "old news"}) {
		t.Error("the deleted app's update moved the new one's")
	}
}

func TestMoveAndUpdateKeepOutOfEachOthersWay(t *testing.T) {
	server := newTestServer(t)
	server.installed("kettle")
	server.offer("2.0.0", "kettle")
	stopWatching("kettle")
	if err := noPendingUpdate("kettle"); err != nil {
		t.Fatal(err)
	}
	if err := New(io.Discard).StoreUpdate("kettle", false); err == nil || !strings.Contains(err.Error(), "being moved or restored") {
		t.Errorf("began while the app was moving: %v", err)
	}
	if saved, _ := os.ReadDir(storeDir("kettle")); len(saved) != 1 {
		t.Errorf("%d packages: the one for the update that didn't begin should be gone", len(saved))
	}
	watchAgain("kettle")
	server.startUpdate("kettle")
	if err := noPendingUpdate("kettle"); err == nil {
		t.Error("an app can't move with an update nobody would finish there")
	}
}

// Stopped to be moved with the whole server: a check then says nothing about the update.
func TestCheckOfAStoppedAppDoesNotCount(t *testing.T) {
	server := newTestServer(t)
	server.installed("kettle")
	server.offer("2.0.0", "kettle")
	checks(t, func(string) error { stopWatching("kettle"); return errNotAnswering })
	server.startUpdate("kettle")
	host := New(io.Discard)
	host.advanceUpdate("kettle")
	server.mustSync("kettle")
	host.advanceUpdate("kettle")
	if rec := readInstalled()["kettle"]; !in(updateChecking)(rec) {
		t.Fatalf("%+v", rec.Update)
	}
	checks(t, works)
	server.follow()
	watchAgain("kettle")
	if rec := server.reaches("kettle", "ended", over); rec.Version != "2.0.0" {
		t.Errorf("%+v", rec)
	}
}

// Another server's backup, put back here: the folders are new ones.
func TestRestoredDuringAnUpdate(t *testing.T) {
	for name, check := range map[string]func(string) error{"2.0.0": works, "1.0.0": fails} {
		for _, during := range []updateState{updateWaiting, updateWaitingBack} {
			t.Run(name+" "+string(during), func(t *testing.T) {
				server := newTestServer(t)
				server.installed("kettle")
				server.offer("2.0.0", "kettle")
				checks(t, check)
				server.startUpdate("kettle")
				host := New(io.Discard)
				for !in(during)(readInstalled()["kettle"]) {
					if !host.updateStep("kettle") {
						if over(readInstalled()["kettle"]) {
							t.Skip("an update that works never goes back")
						}
						server.mustSync("kettle")
					}
				}
				server.deploy("kettle", "kettle", "run", programBody, "version", server.files("kettle"))
				if err := restartUpdatesAfterRestore(); err != nil {
					t.Fatal(err)
				}
				server.follow()
				for !over(readInstalled()["kettle"]) {
					server.mustSync("kettle")
				}
				if rec := readInstalled()["kettle"]; rec.Version != name || server.files("kettle") != name {
					t.Errorf("%+v, files of %s", rec, server.files("kettle"))
				}
			})
		}
	}
}

func TestPolicyChangedDuringAnUpdate(t *testing.T) {
	server := newTestServer(t)
	server.installed("kettle")
	server.offer("2.0.0", "kettle")
	checks(t, works)
	server.follow()
	server.startUpdate("kettle")
	server.reaches("kettle", "waited", in(updateWaiting))
	if err := StoreSetPolicy("kettle", "off"); err != nil {
		t.Fatal(err)
	}
	server.mustSync("kettle")
	if rec := server.reaches("kettle", "ended", over); rec.Version != "2.0.0" || rec.Policy != "off" {
		t.Errorf("%+v", rec)
	}
}

func TestPackagesAreKeptUntilTheOutcomeIsKnown(t *testing.T) {
	server := newTestServer(t)
	server.installed("kettle")
	server.offer("1.0.0", "kettle")
	checks(t, fails)
	before := packageFile(readInstalled()["kettle"])
	if err := New(io.Discard).StoreUpdate("kettle", true); err != nil { // the same version again
		t.Fatal(err)
	}
	host := New(io.Discard)
	for !over(readInstalled()["kettle"]) {
		if !fileExists(filepath.Join(storeDir("kettle"), before)) {
			t.Fatalf("%s went away in %s", before, readInstalled()["kettle"].Update.State)
		}
		if !host.updateStep("kettle") {
			server.mustSync("kettle")
		}
	}
	if saved, _ := os.ReadDir(storeDir("kettle")); len(saved) != 1 || saved[0].Name() != before {
		t.Errorf("left %v", saved)
	}
}

// An apt app goes back to the files it had: nook never kept a package of those.
func TestAptUpdateGoesBackToItsFiles(t *testing.T) {
	server := newTestServer(t)
	server.installed("kettle")
	checks(t, fails)
	u, _ := LookupApp("kettle")
	server.deploy("kettle", "kettle", "run", "#!/bin/sh\necho as it was\n", "version", "in place")
	server.mustSync("kettle")
	pending := pendingUpdate{State: updatePlacing, Apt: true, To: "17.5", Kind: "web"}
	var err error
	if pending.Previous, err = previousPackage(u, readInstalled()["kettle"], true); err != nil {
		t.Fatal(err)
	}
	pending.Package = packageFile(readInstalled()["kettle"])
	if err := beginUpdate("kettle", pending); err != nil {
		t.Fatal(err)
	}
	server.follow()
	for !over(readInstalled()["kettle"]) {
		server.mustSync("kettle")
	}
	run, err := os.Stat(filepath.Join(u.Home, "sites", "kettle", "run"))
	if server.files("kettle") != "in place" || err != nil || run.Mode()&0o100 == 0 {
		t.Errorf("files of %q, %v %v", server.files("kettle"), run, err)
	}
	if rec := readInstalled()["kettle"]; rec.Version != "17.5" || !strings.Contains(rec.LastError, "Debian packages stay on 17.5") {
		t.Errorf("%+v", rec)
	}
}

func (s *testServer) canInstall(app string) {
	s.script("useradd", `mkdir -p `+filepath.Join(config.AppsDir, app))
}

func TestInstallIsCheckedOnceItIsLive(t *testing.T) {
	server := newTestServer(t)
	server.offer("1.0.0", "kettle")
	server.canInstall("kettle")
	wait := newAppWait
	newAppWait = 50 * time.Millisecond
	t.Cleanup(func() { newAppWait = wait })
	checks(t, fails)
	server.follow()
	var out bytes.Buffer
	if app, err := New(&out).StoreInstall(InstallOpts{ID: "kettle"}); err != nil || app != "kettle" {
		t.Fatalf("%q %v\n%s", app, err, out.String())
	}
	if job := jobOf(t, "kettle"); job.Done || !job.Waiting || job.Action != "install" {
		t.Errorf("%+v", job)
	}
	server.mustSync("kettle")
	rec := server.reaches("kettle", "ended", over)
	if _, err := LookupApp("kettle"); err != nil || rec.Version != "1.0.0" || rec.LastError != "" {
		t.Errorf("an install that fails its check stays: %v %+v", err, rec)
	}
	if job := jobOf(t, "kettle"); !job.Done || job.Error != "" || !strings.Contains(job.Warning, errNotAnswering.Error()) {
		t.Errorf("%+v", job)
	}
}

func TestRefusedInstallIsRemoved(t *testing.T) {
	server := newTestServer(t)
	server.offer("1.0.0", "kettle")
	server.canInstall("kettle")
	watcher, err := newSiteWatcher(func(app string) error { _, err := server.sync(app); return err })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { (&syncRuns{started: make(chan string), goOn: make(chan error)}).end(watcher) })
	server.write(config.ConfigFile, "BASE_DOMAIN=example.com\nPORT_MIN=20000\nPORT_MAX=29999\nRESERVED_SUBDOMAINS=\"kettle\"\n")
	if _, err := New(io.Discard).StoreInstall(InstallOpts{ID: "kettle"}); err == nil || !strings.Contains(err.Error(), "set aside") {
		t.Errorf("%v", err)
	}
	if _, err := LookupApp("kettle"); err == nil || len(readInstalled()) != 0 {
		t.Errorf("%+v", readInstalled())
	}
}
