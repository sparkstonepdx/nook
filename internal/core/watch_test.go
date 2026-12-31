package core

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/publishing"
)

const testLimit = 20 * time.Second // only ends a test that's stuck

func TestSyncTurns(t *testing.T) {
	for _, row := range []struct {
		from  syncTurn
		event turnEvent
		to    syncTurn
		start bool
	}{
		{turnResting, filesChanged, turnSyncing, true},
		{turnResting, syncFinished, turnResting, false},
		{turnSyncing, filesChanged, turnSyncingAgain, false},
		{turnSyncing, syncFinished, turnResting, false},
		{turnSyncingAgain, filesChanged, turnSyncingAgain, false},
		{turnSyncingAgain, syncFinished, turnSyncing, true},
	} {
		if to, start := row.from.next(row.event); to != row.to || start != row.start {
			t.Errorf("%v on %v: %v %v", row.from, row.event, to, start)
		}
	}
}

// syncRuns stands in for nook-sync@APP.service: each run says it started, then waits to be let go on.
type syncRuns struct {
	started chan string
	goOn    chan error
}

func watchWith(t *testing.T, server *testServer) *syncRuns {
	t.Helper()
	runs := &syncRuns{started: make(chan string), goOn: make(chan error)}
	watcher, err := newSiteWatcher(func(app string) error {
		_, err := server.sync(app)
		runs.started <- app
		return errors.Join(err, <-runs.goOn)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { runs.end(watcher) })
	return runs
}

// end closes the watcher and lets what it started finish, so nothing outlives the test's folder.
func (r *syncRuns) end(watcher *siteWatcher) {
	watcher.queue.Close()
	close(r.goOn)
	resting := func() bool {
		watcher.mu.Lock()
		defer watcher.mu.Unlock()
		for _, turn := range watcher.turns {
			if turn != turnResting {
				return false
			}
		}
		return watcher.ended != nil
	}
	for !resting() {
		select {
		case <-r.started:
		default:
			runtime.Gosched()
		}
	}
}

func (r *syncRuns) expect(t *testing.T, app string) {
	t.Helper()
	select {
	case got := <-r.started:
		if got != app {
			t.Fatalf("synced %s, want %s", got, app)
		}
	case <-time.After(testLimit):
		t.Fatalf("no sync of %s", app)
	}
}

// finishUntilLive lets syncs go on until this version of the site is live, and counts them.
func (r *syncRuns) finishUntilLive(t *testing.T, app, site string) int {
	t.Helper()
	version, err := publishing.FolderVersion(publishing.CurrentFolder, filepath.Join(config.AppsDir, app, "sites", site))
	if err != nil {
		t.Fatal(err)
	}
	limit := time.After(testLimit)
	for runs := 0; ; {
		if record, _ := publishing.Read(app); record.Of(site, version).State == publishing.Live {
			return runs
		}
		select {
		case r.goOn <- nil:
		case <-r.started:
			runs++
		case <-limit:
			record, _ := publishing.Read(app)
			t.Fatalf("%s never went live: %+v", site, record.Sites)
		}
	}
}

// G4: the sync has already looked when the second deploy lands.
func TestChangeDuringASync(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	runs := watchWith(t, server)
	server.deploy("wren", "blog", "index.html", "one")
	runs.expect(t, "wren")
	server.deploy("wren", "blog", "index.html", "two")
	runs.finishUntilLive(t, "wren", "blog")
	served, _ := os.ReadFile(filepath.Join(config.WWWDir, "wren", "blog", "index.html"))
	if string(served) != "two" {
		t.Fatalf("serving %q", served)
	}
}

// G4: a burst used to trip systemd's start limit, and the watcher stopped for good.
func TestBurstOfDeploys(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	runs := watchWith(t, server)
	server.deploy("wren", "first", "index.html", "one")
	runs.expect(t, "wren")
	const deploys = 60
	last := ""
	for i := range deploys {
		last = fmt.Sprintf("site-%d", i)
		server.deploy("wren", last, "index.html", "one")
	}
	if n := runs.finishUntilLive(t, "wren", last); n > deploys/2 {
		t.Errorf("%d syncs for %d deploys during one sync", n, deploys)
	}
	server.deploy("wren", "after", "index.html", "one")
	runs.finishUntilLive(t, "wren", "after")
}

func TestChangesWhileNookWasStopped(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.app("robin")
	server.deploy("robin", "news", "index.html", "one")
	server.mustSync("robin")
	server.deploy("wren", "blog", "index.html", "one")
	runs := watchWith(t, server)
	runs.expect(t, "wren") // robin is in step, so it isn't touched
	runs.goOn <- nil
	runs.finishUntilLive(t, "wren", "blog")
}

func TestFailedLoadIsTriedWhenNookStarts(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "blog", "index.html", "one")
	server.set("reload-exit", "1")
	server.sync("wren")
	server.set("reload-exit", "0")
	runs := watchWith(t, server)
	runs.expect(t, "wren")
	runs.finishUntilLive(t, "wren", "blog")
}

func TestNewAppIsWatched(t *testing.T) {
	server := newTestServer(t)
	runs := watchWith(t, server)
	server.app("wren")
	server.deploy("wren", "blog", "index.html", "one")
	runs.finishUntilLive(t, "wren", "blog")
}

func TestUnwatchedUntilWatchedAgain(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.app("robin")
	runs := watchWith(t, server)
	stopWatching("wren")
	server.deploy("wren", "blog", "index.html", "one")
	server.deploy("robin", "news", "index.html", "one")
	runs.finishUntilLive(t, "robin", "news")
	if state := server.state("wren", "blog").State; state != "" {
		t.Fatalf("published an app that's being moved: %s", state)
	}
	watchAgain("wren")
	runs.finishUntilLive(t, "wren", "blog")
}

func TestSyncThatDiedIsSettled(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "blog", "index.html", "one")
	record := publishing.Record{Sites: map[string]publishing.Status{
		"blog": {State: publishing.Preparing, Version: "1"}, "news": {State: publishing.Loading, Version: "2"}, "docs": {State: publishing.Live, Version: "3"},
	}}
	if err := publishing.Write("wren", os.Getgid(), record); err != nil {
		t.Fatal(err)
	}
	endUnfinishedSync("wren")
	for site, want := range map[string]publishing.State{"blog": publishing.Failed, "news": publishing.LoadFailed, "docs": publishing.Live} {
		if status := server.state("wren", site); status.State != want || (status.Why == "") != (want == publishing.Live) {
			t.Errorf("%s: %+v, want %s", site, status, want)
		}
	}
}

// systemd joins a start to a run that's already going, which may have looked before the change.
func TestStartThatJoinedAnOlderRun(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "blog", "index.html", "one")
	starts := 0
	watcher := &siteWatcher{runSync: func(app string) error {
		if starts++; starts == 1 {
			return nil
		}
		_, err := server.sync(app)
		return err
	}}
	watcher.syncApp("wren")
	if status := server.state("wren", "blog"); status.State != publishing.Live || starts != 2 {
		t.Fatalf("%d starts, %+v", starts, status)
	}
	watcher.syncApp("wren")
	if starts != 3 {
		t.Fatalf("%d starts: one is enough when it saw everything", starts)
	}
}

func TestWatcherSettlesARunThatDied(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "blog", "index.html", "one")
	watcher := &siteWatcher{runSync: func(app string) error {
		sites, err := openDirNoFollow(filepath.Join(config.AppsDir, app, sitesFolder))
		if err != nil {
			return err
		}
		defer sites.close()
		record, _ := publishing.Read(app)
		startSync(record, sites)
		return errors.Join(publishing.Write(app, os.Getgid(), record), errors.New("killed"))
	}}
	watcher.syncApp("wren")
	if status := server.state("wren", "blog"); status.State != publishing.Failed || status.Why != syncStopped {
		t.Fatalf("whoever deployed it would wait for good: %+v", status)
	}
}

func TestCheckNowWatchesAgain(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	stopWatching("wren")
	server.deploy("wren", "blog", "index.html", "one")
	t.Cleanup(func() {
		if theWatcher.siteWatcher != nil {
			watcher := theWatcher.siteWatcher
			theWatcher.siteWatcher = nil
			(&syncRuns{started: make(chan string), goOn: make(chan error)}).end(watcher)
		}
	})
	if state := watcherState("wren"); state != "failed" {
		t.Errorf("nothing is watching yet: %s", state)
	}
	if err := New(io.Discard).CheckNow("wren"); err != nil {
		t.Fatal(err)
	}
	if state := watcherState("wren"); state != "active" || server.state("wren", "blog").State != publishing.Live {
		t.Fatalf("watcher %s, site %+v", state, server.state("wren", "blog"))
	}
	stopWatching("wren")
	if state := watcherState("wren"); state != "inactive" {
		t.Errorf("%s", state)
	}
}

func TestPathUnitsAreRetired(t *testing.T) {
	server := newTestServer(t)
	template := filepath.Join(config.UnitsDir, "nook-sync@.path")
	server.write(template, "[Path]\n")
	wants := filepath.Join(config.UnitsDir, "multi-user.target.wants")
	os.Mkdir(wants, 0o755)
	os.Symlink(template, filepath.Join(wants, "nook-sync@wren.path"))
	retirePathUnits()
	retirePathUnits()
	if server.calls("disable --now nook-sync@wren.path") != 1 || server.calls("daemon-reload") != 1 || fileExists(template) {
		t.Fatal("the old watcher should go, once")
	}
}
