package core

// Following store updates to their end. It wakes when a site's publishing record changes, when an update begins and
// when a hold on an app ends, never on a timer, and holds no lock while it waits. Each app has its own turn, so
// one that waits holds up nobody else.

import (
	"bufio"
	"cmp"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/inotify"
	"github.com/sparkstonepdx/nook/internal/publishing"
	"github.com/sparkstonepdx/nook/internal/update"
)

type updateFollower struct {
	appTurns
	host   *Host
	queue  *inotify.Watcher
	pauses int           // the queue's id for PausedDir
	ended  chan struct{} // closed when it stopped following
}

// FollowUpdates takes every unfinished update on from where it is, now and from now on.
func FollowUpdates(out io.Writer) (*updateFollower, error) {
	queue, err := inotify.Open()
	if err != nil {
		return nil, err
	}
	follower := &updateFollower{host: New(out), queue: queue, ended: make(chan struct{})}
	follower.appTurns = appTurns{run: follower.host.advanceUpdate, turns: map[string]syncTurn{}}
	os.MkdirAll(config.PublishDir, 0o755)
	for _, folder := range []string{config.UnwatchedDir, config.PausedDir, config.SyncAskedDir} {
		os.MkdirAll(folder, 0o755)
	}
	for folder, change := range map[string]uint32{
		config.PublishDir: syscall.IN_MOVED_TO, filepath.Dir(config.StoreFile): syscall.IN_MOVED_TO, config.UnwatchedDir: syscall.IN_DELETE,
		config.PausedDir: syscall.IN_DELETE, config.SyncAskedDir: syscall.IN_CLOSE_WRITE,
	} {
		id, err := queue.AddFolder(folder, change)
		if err != nil {
			queue.Close()
			return nil, fmt.Errorf("watching %s: %w", folder, err)
		}
		if folder == config.PausedDir {
			follower.pauses = id
		}
	}
	follower.lookAtAll()
	go follower.follow()
	return follower, nil
}

func (f *updateFollower) lookAtAll() {
	for app, rec := range readInstalled() {
		if rec.Update != nil {
			f.changed(app)
		}
	}
}

func (f *updateFollower) follow() {
	defer close(f.ended)
	for {
		event, err := f.queue.Next()
		if err != nil {
			log.Printf("stopped following the Store's updates: %v", err)
			return
		}
		app := strings.TrimSuffix(event.Name, ".json")
		if event.Mask&syscall.IN_Q_OVERFLOW != 0 || event.Name == filepath.Base(config.StoreFile) || event.Watch == f.pauses {
			f.lookAtAll()
		} else if readInstalled()[app].Update != nil {
			f.changed(app)
		}
	}
}

// advanceUpdate takes app's update as far as it goes now.
func (h *Host) advanceUpdate(app string) {
	for h.updateStep(app) {
	}
}

// updateStep does what the update's state asks for and moves it on. False when there's nothing to do until
// something changes.
func (h *Host) updateStep(app string) bool {
	finish, err := beginUpdateStep()
	if err != nil {
		return false
	}
	defer func() { finish() }()
	unlock, err := lockInstalled() // a restore holds it until the app is marked as unwatched
	if err != nil {
		return false
	}
	rec := readInstalled()[app]
	unlock()
	u, err := LookupApp(app)
	if rec.Update == nil || err != nil || onHold(app) {
		return false
	}
	pending := *rec.Update
	if pending.State != updateChecking || siteVersion(u, rec.Site) != pending.Version {
		event, happened := h.nextUpdateEvent(u, rec, pending)
		return happened && h.moveUpdate(app, pending, event)
	}

	finish() // a check can take a minute, and a move or a backup doesn't wait for it
	holdBefore := lastHold()
	problem := updateWorks(app, rec.Site, CatalogApp{Kind: pending.Kind, Health: pending.Health})
	if finish, err = beginUpdateStep(); err != nil {
		finish = func() {}
		return false
	}
	switch {
	case onHold(app): // it's checked again after that
		return false
	case siteVersion(u, rec.Site) != pending.Version:
		return h.moveUpdate(app, pending, updateEvent{name: updateReplaced})
	case problem == nil:
		return h.moveUpdate(app, pending, updateEvent{name: updatePassed})
	case anyPaused(): // this app may need one that's paused, like its database
		return false
	case lastHold() != holdBefore: // it, or one it needs, was paused or stopped meanwhile: the check says nothing
		return true
	}
	return h.moveUpdate(app, pending, updateEvent{name: updateUnhealthy, why: problem.Error()})
}

// updateWorks is a var for tests.
var updateWorks = healthy

func (h *Host) nextUpdateEvent(u *AppUser, rec Installed, pending pendingUpdate) (updateEvent, bool) {
	switch pending.State {
	case updatePlacing:
		return stagePackage(u, rec.Site, pending.Package), true
	case updatePlacingBack:
		if pending.Previous == "" {
			return updateEvent{name: updateNotPlaced, why: "nook has no copy of " + rec.Version}, true
		}
		return stagePackage(u, rec.Site, pending.Previous), true
	case updateSwapping, updateSwappingBack:
		return swapPackage(u, rec.Site, pending), true
	}
	if siteVersion(u, rec.Site) != pending.Version {
		return updateEvent{name: updateReplaced}, true
	}
	record, _ := publishing.Read(u.Name)
	switch status := record.Of(rec.Site, pending.Version); status.State.Answer() {
	case publishing.AnswerLive:
		return updateEvent{name: updateLive}, true
	case publishing.AnswerWaiting:
		return updateEvent{}, false
	default:
		why := status.Reason()
		if status.State == publishing.LoadFailed {
			why = "the web server didn't load it"
		}
		return updateEvent{name: updateNotLive, why: why}, true
	}
}

// siteVersion is the folder that's in place for site now; empty when there's none.
func siteVersion(u *AppUser, site string) string {
	sites, err := openDirNoFollow(filepath.Join(u.Home, sitesFolder))
	if err != nil {
		return ""
	}
	defer sites.close()
	version, _ := publishing.FolderVersion(sites.fd, site)
	return version
}

func stagePackage(u *AppUser, site, file string) updateEvent {
	before := siteVersion(u, site)
	version, err := inTwoTries(func() (string, error) {
		pkg, err := os.Open(filepath.Join(storeDir(u.Name), file))
		if err != nil {
			return "", err
		}
		defer pkg.Close()
		out, err := u.asAppIn(pkg, maxCommandOutput, "internal-stage", site, strconv.FormatInt(config.Load().SiteMaxBytes, 10))
		return strings.TrimSpace(string(out)), err
	})
	if err != nil {
		return updateEvent{name: updateNotPlaced, why: cmp.Or(version, err.Error())}
	}
	return updateEvent{name: updateStaged, version: version, before: before}
}

func swapPackage(u *AppUser, site string, pending pendingUpdate) updateEvent {
	said, err := inTwoTries(func() (string, error) {
		out, err := u.asAppIn(nil, maxCommandOutput, "internal-swap", site, pending.Version, pending.Before)
		return strings.TrimSpace(string(out)), err
	})
	var exit *exec.ExitError
	switch {
	case err == nil:
		return updateEvent{name: updateSwapped}
	case errors.As(err, &exit) && exit.ExitCode() == publishing.ExitReplaced:
		return updateEvent{name: updateReplaced}
	default:
		return updateEvent{name: updateNotPlaced, why: cmp.Or(said, err.Error())}
	}
}

const maxCommandOutput = 64 << 10

// inTwoTries runs a step again when a signal ended it: that says nothing about the update. Both steps can be done
// twice.
func inTwoTries(step func() (string, error)) (string, error) {
	out, err := step()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == -1 {
		return step()
	}
	return out, err
}

// updateEnded tidies up after an update whose outcome is saved.
func (h *Host) updateEnded(rec Installed, pending pendingUpdate, outcome updateOutcome) {
	switch {
	case outcome.problem != "":
		h.say("%s: %s", rec.App, outcome.problem)
	case outcome.warning != "":
		h.say("%s", outcome.warning)
	default:
		h.say("%s is on %s", rec.App, pending.To)
	}
	if outcome.notify {
		update.Notify("nook: "+rec.App+" wasn't updated", outcome.problem+".")
	}
	keep := []string{packageFile(rec), pending.Previous}
	if outcome.problem == "" {
		keep = append(keep, pending.Package)
	}
	prunePackages(rec.App, keep...)
}

// ---- packages ----

// packageFile is the saved package of the version a record says is installed.
func packageFile(rec Installed) string {
	return cmp.Or(rec.Package, safeVersion(rec.Version)+packageExtension)
}

const packageExtension = ".tgz"

// previousPackage is what an update goes back to: the installed version's saved package, or, when there's none, a
// copy of the files that are in place.
func previousPackage(u *AppUser, rec Installed, asInPlace bool) (string, error) {
	if saved := packageFile(rec); !asInPlace && fileExists(filepath.Join(storeDir(rec.App), saved)) {
		return saved, nil
	}
	return addPackage(rec.App, rec.Version, func(w io.Writer) error {
		zipped := gzip.NewWriter(w)
		limit := config.Load().SiteMaxBytes
		if err := u.AsAppStream(func(r io.Reader) error { _, err := io.Copy(zipped, bufio.NewReader(r)); return err },
			"internal-pack", filepath.Join(u.Home, sitesFolder, rec.Site), strconv.FormatInt(limit, 10)); err != nil {
			return err
		}
		return zipped.Close()
	})
}

// addPackage saves a package under a name no other has, so it can't overwrite one an update may go back to.
func addPackage(app, version string, write func(io.Writer) error) (string, error) {
	dir := storeDir(app)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, safeVersion(version)+"-*"+packageExtension)
	if err != nil {
		return "", err
	}
	err = write(file)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return filepath.Base(file.Name()), nil
}

func copyPackage(app, version, pkg string) (string, error) {
	return addPackage(app, version, func(w io.Writer) error {
		source, err := os.Open(pkg)
		if err != nil {
			return err
		}
		defer source.Close()
		_, err = io.Copy(w, source)
		return err
	})
}

// ---- waiting for one, on the command line ----

func UpdatePending(app string) bool { return readInstalled()[app].Update != nil }

// AwaitUpdate waits until app has no unfinished update, however long that is, and says how it ended.
func AwaitUpdate(app string) (string, error) {
	changes, err := inotify.Open()
	if err != nil {
		return "", err
	}
	defer changes.Close()
	if _, err := changes.AddFolder(filepath.Dir(config.StoreFile), syscall.IN_MOVED_TO); err != nil {
		return "", err
	}
	for UpdatePending(app) {
		if _, err := changes.Next(); err != nil {
			return "", err
		}
	}
	ended, _ := readJob(app)
	if ended.Error != "" {
		return "", errors.New(ended.Error)
	}
	return cmp.Or(ended.Warning, app+" works"), nil
}
