package core

// Every way nook can start an app, tried while a move or a backup says it must not, and what happens afterwards.

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/publishing"
)

var heldStates = []moveState{moveStopping, moveStopped, moveMoved, moveArriving, moveUnknown}

func (s *oneAppServer) hold(state moveState) {
	s.t.Helper()
	if err := saveMoveState(state); err != nil {
		s.t.Fatal(err)
	}
}

// watching is the helper's watcher, with a count of the syncs it started.
type watching struct {
	server  *oneAppServer
	watcher *siteWatcher
	syncs   atomic.Int64
}

func (s *oneAppServer) watchSites() *watching {
	s.t.Helper()
	w := &watching{server: s}
	watcher, err := newSiteWatcher(func(app string) error {
		w.syncs.Add(1)
		_, err := s.sync(app)
		return err
	})
	if err != nil {
		s.t.Fatal(err)
	}
	w.watcher = watcher
	s.t.Cleanup(func() {
		watcher.queue.Close()
		s.waitUntil("the watcher ends", func() bool { return watcher.stopped() != nil && w.resting() })
	})
	return w
}

func (w *watching) resting() bool {
	w.watcher.mu.Lock()
	defer w.watcher.mu.Unlock()
	for _, turn := range w.watcher.turns {
		if turn != turnResting {
			return false
		}
	}
	return true
}

// lookedAt waits until the watcher has seen a change to app and is done with it.
func (w *watching) lookedAt(app string) {
	w.server.t.Helper()
	w.server.waitUntil("the watcher has looked at "+app, func() bool {
		w.watcher.mu.Lock()
		turn, seen := w.watcher.turns[app]
		w.watcher.mu.Unlock()
		return seen && turn == turnResting
	})
}

func (w *watching) wantNoSync(why string) {
	w.server.t.Helper()
	if n := w.syncs.Load(); n > 0 {
		w.server.t.Errorf("%s: %d syncs", why, n)
	}
}

func (s *oneAppServer) waitLive(site string) {
	s.t.Helper()
	s.waitUntil(site+" is live", func() bool { return s.state("blog", site).State == publishing.Live })
}

// starts counts what was asked of systemd that starts an app.
func (s *oneAppServer) starts() int {
	n := 0
	for _, call := range strings.Split(s.read(s.systemdLog), "\n") {
		if verb, unit, _ := strings.Cut(call, " "); verb == "start" || verb == "restart" {
			if strings.HasPrefix(unit, "nook-site-") || strings.HasPrefix(unit, "nook-cron-") {
				n++
			}
		}
	}
	return n
}

// closeHelperWatcher ends the watcher Check now starts, before the test's folder goes.
func (s *oneAppServer) closeHelperWatcher() {
	s.t.Cleanup(func() {
		theWatcher.mu.Lock()
		watcher := theWatcher.siteWatcher
		theWatcher.siteWatcher = nil
		theWatcher.mu.Unlock()
		if watcher == nil {
			return
		}
		watcher.queue.Close()
		s.waitUntil("the helper's watcher ends", func() bool { return watcher.stopped() != nil && (&watching{watcher: watcher}).resting() })
	})
}

func TestNothingIsPublishedWhileHeld(t *testing.T) {
	for _, state := range heldStates {
		t.Run(string(state), func(t *testing.T) {
			s := newOneAppServer(t)
			s.hold(state)
			before := s.starts()

			running := s.watchSites()
			s.deploy("blog", "api", "run", programBody)
			running.lookedAt("blog")
			running.wantNoSync("a change in sites/")

			started := s.watchSites()
			started.lookedAt("blog")
			started.wantNoSync("the helper started, and blog is behind")

			h := New(io.Discard)
			s.closeHelperWatcher()
			stopWatching("blog")
			if err := h.CheckNow("blog"); err == nil || err.Error() != AppsHeld().Error() {
				t.Errorf("Check now: %v", err)
			}
			if !isUnwatched("blog") {
				t.Error("Check now watches an app that's being moved by itself")
			}
			for what, sync := range map[string]func() error{"Sync all, or an update of nook": h.SyncAll, "a changed setting": func() error { return h.Sync("blog") }} {
				if err := sync(); err == nil || err.Error() != AppsHeld().Error() {
					t.Errorf("%s: %v", what, err)
				}
			}
			if state := s.state("blog", "api").State; state != "" {
				t.Errorf("api is %s", state)
			}
			if after := s.starts(); after != before {
				t.Errorf("%d starts:\n%s", after-before, s.read(s.systemdLog))
			}
		})
	}
}

func TestStoreLeavesHeldAppsAlone(t *testing.T) {
	for _, state := range heldStates {
		t.Run(string(state), func(t *testing.T) {
			s := newOneAppServer(t)
			s.installed("kettle")
			s.offer("2.0.0", "kettle")
			s.hold(state)
			h := New(io.Discard)
			for _, force := range []bool{false, true} {
				if err := h.StoreUpdate("kettle", force); err == nil || err.Error() != AppsHeld().Error() {
					t.Errorf("update, force %v: %v", force, err)
				}
			}
			if err := beginUpdate("kettle", pendingUpdate{To: "2.0.0"}); err == nil || err.Error() != AppsHeld().Error() {
				t.Errorf("an update whose download finished: %v", err)
			}
			if _, err := h.StoreInstall(InstallOpts{ID: "kettle", App: "another", Site: "another"}); err == nil || err.Error() != AppsHeld().Error() {
				t.Errorf("install: %v", err)
			}
			if jobs := StoreJobs(); len(jobs) > 0 {
				t.Errorf("downloaded and set up what can't run: %+v", jobs)
			}
			h.StoreCheck() // the nightly one; the stand-in catalog can't be refreshed, which is all it complains about
			if rec := readInstalled()["kettle"]; rec.Version != "1.0.0" || rec.Failed != "" || rec.LastError != "" || rec.Update != nil {
				t.Errorf("the update counts as tried, so it wouldn't be tried again: %+v", rec)
			}
		})
	}
}

// Back to serving in each way there is, from each state.
var waysBack = map[string]struct {
	from moveState
	back func(h *Host) error
}{
	"resumed while stopping":  {moveStopping, func(h *Host) error { return h.MoveResume(false) }},
	"resumed when stopped":    {moveStopped, func(h *Host) error { return h.MoveResume(false) }},
	"resumed after the move":  {moveMoved, func(h *Host) error { return h.MoveResume(true) }},
	"resumed when unreadable": {moveUnknown, func(h *Host) error { return h.MoveResume(true) }},
	"started on the new server without the old one": {moveArriving, func(h *Host) error {
		stopWatching("blog") // as its restore leaves it
		return h.MoveResume(true)
	}},
	"the last backup died": {moveStopping, func(h *Host) error { h.recoverMove(); return nil }},
}

func TestWhatArrivedWhileHeldIsPublished(t *testing.T) {
	for name, way := range waysBack {
		t.Run(name, func(t *testing.T) {
			s := newOneAppServer(t)
			s.hold(way.from)
			w := s.watchSites()
			s.deploy("blog", "api", "run", programBody)
			w.lookedAt("blog")
			w.wantNoSync("before")
			if err := way.back(New(io.Discard)); err != nil {
				t.Fatal(err)
			}
			s.waitLive("api")
		})
	}
}

// The server restarted while held, so /run is empty: nothing there can say what's to be published.
func TestWhatArrivedIsPublishedAfterARestart(t *testing.T) {
	s := newOneAppServer(t)
	s.mustStep("prepare")
	s.deploy("blog", "api", "run", programBody)
	os.RemoveAll(config.UnwatchedDir)
	os.RemoveAll(config.PausedDir)
	w := s.watchSites()
	w.lookedAt("blog")
	w.wantNoSync("the server restarted")
	if err := New(io.Discard).MoveResume(false); err != nil {
		t.Fatal(err)
	}
	s.waitLive("api")
}

// A setting saved while held changes no file in sites/, so only the resume itself can say there's work.
func TestSettingsSavedWhileHeldArePublished(t *testing.T) {
	for name, helperRuns := range map[string]bool{"helper running": true, "helper started later": false} {
		t.Run(name, func(t *testing.T) {
			s := newOneAppServer(t)
			s.mustStep("prepare")
			var w *watching
			if helperRuns {
				w = s.watchSites()
			}
			if err := New(io.Discard).MoveResume(false); err != nil {
				t.Fatal(err)
			}
			if !helperRuns {
				w = s.watchSites()
			}
			s.waitUntil("blog is synced", func() bool { return w.syncs.Load() > 0 })
		})
	}
}

func TestResumeLeavesAnAppThatMovedByItself(t *testing.T) {
	s := newOneAppServer(t)
	stopWatching("blog")
	s.mustStep("prepare")
	before := s.starts()
	w := s.watchSites()
	if err := New(io.Discard).MoveResume(false); err != nil {
		t.Fatal(err)
	}
	if s.starts() != before || fileExists(syncAskedPath("blog")) || !isUnwatched("blog") {
		t.Error("started an app that another server may run")
	}
	w.wantNoSync("resume")
}

// A sync that's going when a move begins finishes first, so it can't start what the move just stopped.
func TestStopWaitsForTheSyncThatIsGoing(t *testing.T) {
	s := newOneAppServer(t)
	unlock, err := Lock()
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- moveBy(lastBackupAsked, moveWork{}) }()
	select {
	case <-stopped:
		unlock()
		t.Fatal("stopped during a sync")
	case <-time.After(100 * time.Millisecond):
	}
	s.wantState(moveServing)
	unlock()
	if err := <-stopped; err != nil {
		t.Error(err)
	}
	s.wantState(moveStopping)
}

func TestPausedAppIsPublishedAfterwards(t *testing.T) {
	s := newOneAppServer(t)
	s.app("robin")
	s.deploy("robin", "news", "index.html", "one")
	if !freezeApp("blog") {
		t.Fatal("not paused")
	}
	before := s.starts()
	running := s.watchSites()
	s.deploy("blog", "api", "run", programBody)
	running.lookedAt("blog")
	started := s.watchSites()
	started.lookedAt("blog")
	h := New(io.Discard)
	s.closeHelperWatcher()
	if err := h.CheckNow("blog"); err != nil {
		t.Errorf("Check now: %v", err)
	}
	if err := h.SyncAll(); err != nil {
		t.Errorf("Sync all: %v", err)
	}
	if s.starts() != before || s.state("blog", "api").State != "" {
		t.Errorf("touched a paused app:\n%s", s.read(s.systemdLog))
	}
	if s.state("robin", "news").State != publishing.Live {
		t.Error("one paused app held up the others")
	}
	thawApp("blog")
	s.waitLive("api")
}

func TestWatcherLeavesAPausedAppAlone(t *testing.T) {
	s := newOneAppServer(t)
	freezeApp("blog")
	w := s.watchSites()
	s.deploy("blog", "api", "run", programBody)
	w.lookedAt("blog")
	w.wantNoSync("a change to a paused app")
}

// A setting saved during a backup has no file to show for it.
func TestSettingsSavedWhilePausedArePublished(t *testing.T) {
	s := newOneAppServer(t)
	w := s.watchSites()
	freezeApp("blog")
	if err := New(io.Discard).Sync("blog"); err != nil {
		t.Fatal(err)
	}
	w.lookedAt("blog")
	w.wantNoSync("still paused")
	thawApp("blog")
	s.waitUntil("blog is synced", func() bool { return w.syncs.Load() > 0 })
}

func TestGuardHasAKilledBackupsAppPublished(t *testing.T) {
	s := newOneAppServer(t)
	w := s.watchSites()
	freezeApp("blog")
	s.deploy("blog", "api", "run", programBody)
	w.lookedAt("blog")
	if err := ThawWhenFreezingEnds(); err != nil {
		t.Fatal(err)
	}
	s.waitLive("api")
}

func TestPauseWaitsForTheSyncThatIsGoing(t *testing.T) {
	s := newOneAppServer(t)
	unlock, err := Lock()
	if err != nil {
		t.Fatal(err)
	}
	paused := make(chan bool, 1)
	go func() { paused <- freezeApp("blog") }()
	select {
	case <-paused:
		unlock()
		t.Fatal("paused an app that's being published")
	case <-time.After(100 * time.Millisecond):
	}
	if strings.Contains(s.read(s.systemdLog), "freeze") {
		t.Error("froze it")
	}
	unlock()
	if !<-paused {
		t.Error("not paused")
	}
}

func TestAppThatCannotPauseIsNotLeftWaiting(t *testing.T) {
	s := newOneAppServer(t)
	s.script("systemctl", `[ "$1" != freeze ]`)
	if freezeApp("blog") || isPaused("blog") {
		t.Error("nothing would ever publish blog again")
	}
}

// Restoring one app: files that arrive as its data is swapped go live after it, with the new data in place.
func TestChangeDuringARestore(t *testing.T) {
	s := newOneAppServer(t)
	w := s.watchSites()
	data := filepath.Join(config.AppsDir, "blog", "data")
	arriving := filepath.Join(s.dir, "arriving")
	os.Mkdir(arriving, 0o755)
	os.WriteFile(filepath.Join(arriving, "index.html"), []byte("new"), 0o644)
	const roomForASync = "0.3"
	s.write("restic", `#!/bin/sh
case "$1" in
  version) echo "restic 0.19.1 compiled with go1.24 on linux/amd64";;
  restore) mkdir -p "$4`+data+`"; echo restored > "$4`+data+`/db";;
esac
`)
	os.Chmod(resticBin, 0o755)
	s.script("systemctl", `echo "$*" >> `+s.systemdLog+`
case "$1" in
  freeze) mv `+arriving+` `+filepath.Join(config.AppsDir, "blog", "sites", "docs")+`; sleep `+roomForASync+`; echo swapping >> `+s.systemdLog+`;;
esac`)
	if err := New(io.Discard).BackupRestoreApp("blog", "latest"); err != nil {
		t.Fatal(err)
	}
	s.waitLive("docs")
	if got := s.read(filepath.Join(data, "db")); got != "restored\n" {
		t.Errorf("data: %q", got)
	}
	calls := s.read(s.systemdLog)
	if during, _, _ := strings.Cut(calls, "swapping"); strings.Contains(during[strings.Index(during, "freeze"):], "caddy") {
		t.Errorf("published blog while its data was being swapped:\n%s", calls)
	}
	if w.syncs.Load() == 0 {
		t.Error("the watcher never got to it")
	}
}

// While held, a restore puts the data back and starts nothing.
func TestRestoreWhileHeldStartsNothing(t *testing.T) {
	s := newOneAppServer(t)
	s.hold(moveMoved)
	before := s.starts()
	data := filepath.Join(config.AppsDir, "blog", "data")
	s.write("restic", "#!/bin/sh\ncase \"$1\" in version) echo 'restic 0.19.1 compiled with go1.24 on linux/amd64';; restore) mkdir -p \"$4"+data+"\";; esac\n")
	os.Chmod(resticBin, 0o755)
	if err := New(io.Discard).BackupRestoreApp("blog", "latest"); err != nil {
		t.Fatal(err)
	}
	if s.starts() != before {
		t.Error("started an app")
	}
}
