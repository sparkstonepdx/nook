package core

// Watching every app's sites/ folder. The helper holds one inotify queue for all of them, which keeps filling while
// a sync runs, so a change is never missed however long the sync takes, and any number of changes in the meantime
// become one more sync. (systemd's path units, which did this before, don't look while the service they started is
// running, and stop for good after a burst.) Each sync still runs as nook-sync@APP.service, whose journal is the
// app's deploy history.

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/inotify"
	"github.com/sparkstonepdx/nook/internal/names"
	"github.com/sparkstonepdx/nook/internal/publishing"
)

const sitesFolder = "sites"

// syncTurn is where the watcher is with one app.
type syncTurn int

const (
	turnResting      syncTurn = iota // in step with what it last saw
	turnSyncing                      // a sync is running
	turnSyncingAgain                 // a sync is running, and something changed since it started
)

type turnEvent int

const (
	filesChanged turnEvent = iota
	syncFinished
)

// next moves an app's turn, and says whether a sync starts now.
func (t syncTurn) next(event turnEvent) (turn syncTurn, start bool) {
	switch t {
	case turnSyncing:
		if event == filesChanged {
			return turnSyncingAgain, false
		}
		return turnResting, false
	case turnSyncingAgain:
		if event == filesChanged {
			return turnSyncingAgain, false
		}
		return turnSyncing, true
	default:
		if event == filesChanged {
			return turnSyncing, true
		}
		return turnResting, false
	}
}

// appTurns runs one thing at a time for each app: again, once, when something changed during a run.
type appTurns struct {
	run   func(app string)
	mu    sync.Mutex
	turns map[string]syncTurn
}

// changed asks for a run for app: now, or right after the one that's going.
func (t *appTurns) changed(app string) {
	if t.move(app, filesChanged) {
		go func() {
			t.run(app)
			for t.move(app, syncFinished) {
				t.run(app)
			}
		}()
	}
}

func (t *appTurns) move(app string, event turnEvent) (start bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.turns[app], start = t.turns[app].next(event)
	return start
}

type folderKind int

const (
	allApps folderKind = iota
	appHome
	appSites
	unwatchedApps
	pausedApps
	syncsAskedFor
)

type watchedFolder struct {
	kind folderKind
	app  string
}

const (
	arrived = syscall.IN_CREATE | syscall.IN_MOVED_TO
	itself  = syscall.IN_DELETE_SELF | syscall.IN_MOVE_SELF
)

var folderChanges = map[folderKind]uint32{
	allApps:       arrived,
	appHome:       arrived | itself,
	appSites:      arrived | itself | syscall.IN_DELETE | syscall.IN_MOVED_FROM | syscall.IN_ATTRIB | syscall.IN_CLOSE_WRITE,
	unwatchedApps: syscall.IN_DELETE,
	pausedApps:    syscall.IN_DELETE,
	syncsAskedFor: syscall.IN_CLOSE_WRITE,
}

type siteWatcher struct {
	appTurns
	runSync func(app string) error
	queue   *inotify.Watcher
	folders map[int]watchedFolder // only the goroutine reading the queue uses it, once started
	ended   error                 // why it stopped watching, if it did
}

// startSyncService runs one sync and waits for it.
func startSyncService(app string) error {
	out, err := Run("systemctl", "start", "nook-sync@"+app+".service")
	if err != nil {
		return fmt.Errorf("%v: %s", err, lastLines(out, 1))
	}
	return nil
}

// newSiteWatcher watches every app from now on, then syncs those that changed while nobody was watching or whose
// last sync didn't finish.
func newSiteWatcher(runSync func(app string) error) (*siteWatcher, error) {
	queue, err := inotify.Open()
	if err != nil {
		return nil, err
	}
	w := &siteWatcher{runSync: runSync, queue: queue, folders: map[int]watchedFolder{}}
	w.appTurns = appTurns{run: w.syncApp, turns: map[string]syncTurn{}}
	for path, kind := range map[string]folderKind{config.UnwatchedDir: unwatchedApps, config.PausedDir: pausedApps, config.SyncAskedDir: syncsAskedFor} {
		os.MkdirAll(path, 0o755)
		err = errors.Join(err, w.watch(path, watchedFolder{kind: kind}))
	}
	if err := errors.Join(err, w.watch(config.AppsDir, watchedFolder{kind: allApps})); err != nil {
		queue.Close()
		return nil, err
	}
	for _, app := range w.appFolders() {
		w.watchApp(app)
	}
	go w.follow()
	return w, nil
}

func (w *siteWatcher) appFolders() []string {
	entries, _ := os.ReadDir(config.AppsDir)
	var apps []string
	for _, entry := range entries {
		if names.App(entry.Name()) {
			apps = append(apps, entry.Name())
		}
	}
	return apps
}

func (w *siteWatcher) watch(path string, folder watchedFolder) error {
	id, err := w.queue.AddFolder(path, folderChanges[folder.kind])
	if err != nil {
		return fmt.Errorf("watching %s: %w", path, err)
	}
	w.folders[id] = folder
	return nil
}

// watchApp watches an app's folder and the sites/ in it, whichever of them there is so far.
func (w *siteWatcher) watchApp(app string) {
	home := filepath.Join(config.AppsDir, app)
	if err := w.watch(home, watchedFolder{appHome, app}); err != nil {
		log.Print(err)
		return
	}
	if err := w.watch(filepath.Join(home, sitesFolder), watchedFolder{appSites, app}); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Print(err)
		}
		return
	}
	if publishingBehind(app) {
		w.changed(app)
	}
}

func (w *siteWatcher) follow() {
	for {
		event, err := w.queue.Next()
		if err != nil {
			w.mu.Lock()
			w.ended = err
			w.mu.Unlock()
			log.Printf("stopped watching the apps' files: %v", err)
			return
		}
		w.handle(event)
	}
}

func (w *siteWatcher) handle(event inotify.Event) {
	if event.Mask&syscall.IN_Q_OVERFLOW != 0 { // more changes than the queue holds: any app may be among them
		for _, app := range w.appFolders() {
			w.watchApp(app)
			w.changed(app)
		}
		return
	}
	folder, known := w.folders[event.Watch]
	if !known {
		return
	}
	if event.Mask&syscall.IN_IGNORED != 0 {
		delete(w.folders, event.Watch)
		return
	}
	if event.Mask&syscall.IN_MOVE_SELF != 0 {
		w.queue.Remove(event.Watch)
		return
	}
	switch folder.kind {
	case allApps:
		if names.App(event.Name) {
			w.watchApp(event.Name)
		}
	case appHome:
		if event.Name == sitesFolder {
			w.watchApp(folder.app)
		}
	case appSites:
		if sitesEventMatters(event) {
			w.changed(folder.app)
		}
	case unwatchedApps, syncsAskedFor:
		w.changed(event.Name)
	case pausedApps:
		if publishingBehind(event.Name) {
			w.changed(event.Name)
		}
	}
}

// sitesEventMatters leaves out a deploy's own staging folders and sync taking a restart mark away.
func sitesEventMatters(event inotify.Event) bool {
	if strings.HasPrefix(event.Name, restartMark) {
		return event.Mask&(syscall.IN_CLOSE_WRITE|syscall.IN_MOVED_TO) != 0
	}
	return !strings.HasPrefix(event.Name, ".")
}

func (w *siteWatcher) syncApp(app string) {
	if _, err := LookupApp(app); err != nil || onHold(app) {
		return // whatever ends that says so, and the app is looked at again then
	}
	os.Remove(syncAskedPath(app))
	w.syncOnce(app)
	// systemd joins a start to a run that's already going, from before this helper or by hand. That one may have
	// looked before the change, and it's over now, so this start is a run of its own.
	if changedSinceSync(app) {
		w.syncOnce(app)
	}
}

func (w *siteWatcher) syncOnce(app string) {
	if err := w.runSync(app); err != nil {
		log.Printf("%s: sync: %v", app, err)
		endUnfinishedSync(app)
	}
}

const syncStopped = "nook was stopped while it was publishing this. " + tryNow

// endUnfinishedSync settles what a sync that died left half way.
func endUnfinishedSync(app string) {
	unlock, err := Lock()
	if err != nil {
		return
	}
	defer unlock()
	u, err := LookupApp(app)
	record, known := publishing.Read(app)
	if err != nil || !known {
		return
	}
	record.MoveAll(publishing.Event{Name: publishing.SyncEnded, Why: syncStopped})
	if err := publishing.Write(app, u.GID, record); err != nil {
		log.Printf("%s: %v", app, err)
	}
}

// changedSinceSync says whether sites/ has something no sync has started on.
func changedSinceSync(app string) bool {
	return anySite(app, func(status publishing.Status) bool { return status.State == publishing.Waiting })
}

// publishingBehind says whether app needs a sync: something changed, or the last one didn't get to its end or didn't
// get it live.
func publishingBehind(app string) bool {
	if record, _ := publishing.Read(app); record.Unfinished != nil || fileExists(syncAskedPath(app)) {
		return true
	}
	return anySite(app, func(status publishing.Status) bool {
		return status.State.Answer() == publishing.AnswerWaiting || status.State == publishing.LoadFailed
	})
}

func anySite(app string, matches func(publishing.Status) bool) bool {
	sites, err := openDirNoFollow(filepath.Join(config.AppsDir, app, sitesFolder))
	if err != nil {
		return false
	}
	defer sites.close()
	for _, name := range sites.names() {
		if strings.HasPrefix(name, restartMark) {
			return true
		}
	}
	record, _ := publishing.Read(app)
	versions := siteVersions(sites)
	for site, version := range versions {
		if matches(record.Of(site, version)) {
			return true
		}
	}
	return len(record.Sites) > len(versions) // one was removed
}

// ---- turning it off and on for one app, while it moves or is restored ----

func unwatchedPath(app string) string { return filepath.Join(config.UnwatchedDir, app) }

func isUnwatched(app string) bool { return fileExists(unwatchedPath(app)) }

// stopWatching leaves app's new files unpublished until watchAgain or a reboot.
func stopWatching(app string) {
	os.MkdirAll(config.UnwatchedDir, 0o755)
	os.WriteFile(unwatchedPath(app), nil, 0o644)
	noteHold()
}

// watchAgain also publishes what changed in between: the helper sees the mark go.
func watchAgain(app string) { os.Remove(unwatchedPath(app)) }

// ---- asking for a sync that can't be now ----

func syncAskedPath(app string) string { return filepath.Join(config.SyncAskedDir, app) }

// askForSync has the helper sync app as soon as it may, also when the helper isn't running now.
func askForSync(app string) {
	os.MkdirAll(config.SyncAskedDir, 0o755)
	os.WriteFile(syncAskedPath(app), nil, 0o644)
}

// ---- the helper's watcher ----

var theWatcher struct {
	mu sync.Mutex
	*siteWatcher
}

// WatchSites starts the helper's watcher, unless it's running, and says whether it is now.
func WatchSites() bool {
	theWatcher.mu.Lock()
	defer theWatcher.mu.Unlock()
	if theWatcher.siteWatcher != nil && theWatcher.stopped() == nil {
		return true
	}
	watcher, err := newSiteWatcher(startSyncService)
	if err != nil {
		log.Printf("couldn't watch the apps' files: %v", err)
		return false
	}
	theWatcher.siteWatcher = watcher
	return true
}

func (w *siteWatcher) stopped() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ended
}

// watcherState is what the dashboard shows for app, in systemd's words.
func watcherState(app string) string {
	theWatcher.mu.Lock()
	defer theWatcher.mu.Unlock()
	switch {
	case theWatcher.siteWatcher == nil || theWatcher.stopped() != nil:
		return "failed"
	case isUnwatched(app), heldByMove(app) != nil, AppsHeld() != nil:
		return "inactive"
	default:
		return "active"
	}
}

// retirePathUnits removes the path units an older nook watched with, once this one is watching instead.
func retirePathUnits() {
	template := filepath.Join(config.UnitsDir, "nook-sync@.path")
	if !fileExists(template) {
		return
	}
	enabled, _ := filepath.Glob(filepath.Join(config.UnitsDir, "*.wants", "nook-sync@*.path"))
	for _, link := range enabled {
		systemctl("disable", "--now", filepath.Base(link))
	}
	os.Remove(template)
	systemctl("daemon-reload")
}

// CheckNow publishes app's files, and goes back to watching them if that had stopped.
func (h *Host) CheckNow(app string) error {
	if err := notMoving(app); err != nil {
		return err
	}
	if _, err := LookupApp(app); err != nil {
		return err
	}
	if err := AppsHeld(); err != nil {
		return err
	}
	watchAgain(app)
	WatchSites()
	return h.Sync(app)
}
