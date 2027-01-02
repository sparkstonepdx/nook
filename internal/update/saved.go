package update

// A copy of everything nook keeps, taken before a new version runs for the first time. If that version doesn't work,
// the old one gets its data back as it was, not as the new one changed it.
//
// Nothing else changes that data in the meantime: the finisher holds the lock that every change to an app takes, the
// page and the helper refuse the other changes (Trying), and the helper's own work waits (Settled).

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/sparkstonepdx/nook/internal/config"
)

// HasAppLock is set for what the finisher runs: it has the lock on apps already, for them too.
const HasAppLock = "NOOK_HAS_APP_LOCK"

// savedFolder is one that nook keeps data in, and rsync's rules for which of it is nook's.
type savedFolder struct {
	path  string
	rules []string
	links bool // the files are only ever replaced, never written to, so links to them are a copy
}

// vars for tests
var (
	savedDir     = config.LibDir + "/before-update" // on the same disk as the sites, for the links
	appLock      = config.LockFile
	etcNook      = "/etc/nook"
	savedFolders = nookFolders
	reloadUnits  = func() error { return exec.Command("systemctl", "daemon-reload").Run() }
	unitVerb     = func(verb, unit string) error { return exec.Command("systemctl", verb, unit).Run() }
)

// TryLater is the answer to a request that would change something while a new version is being tried.
const TryLater = "nook is finishing an update. Try again in a minute"

func nookFolders() []savedFolder {
	return []savedFolder{
		{path: etcNook},
		{path: config.WebStateDir},
		{path: config.SSHKeysDir},
		{path: config.CaddyDir},
		{path: config.LibDir, rules: []string{
			"--exclude=/" + filepath.Base(savedDir) + "*", "--exclude=/update*", // this update's own
			"--exclude=/" + filepath.Base(config.WWWDir), "--exclude=/" + filepath.Base(config.RuntimeDir),
			"--exclude=/.store-*", "--exclude=/backup/cache"}},
		{path: config.WWWDir, links: true},
		{path: config.RuntimeDir, links: true},
		{path: config.UnitsDir, rules: []string{
			"--exclude=" + finisherUnit, "--include=/nook-*", "--include=/nook-*/**", "--include=/caddy.service.d/", "--include=/caddy.service.d/nook*",
			"--include=/*.wants/", "--include=/*.wants/nook-*", "--exclude=*"}},
	}
}

var errNothingSaved = errors.New("there's no copy of nook's data")

// an open lock file has to stay the same file, or two processes could both hold it
const neverLocks = "--exclude=*.lock"

// mirror makes to the same as from, and gives back what it changed there.
func mirror(from, to string, options ...string) ([]string, error) {
	args := append([]string{"-aHAX", "--numeric-ids", "--delete", "--out-format=%n", neverLocks}, options...)
	command := exec.Command("rsync", append(args, from+"/", to+"/")...)
	var trouble strings.Builder
	command.Stderr = &trouble
	out, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("copying %s: %v %s", from, err, strings.TrimSpace(trouble.String()))
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n"), nil
}

// saveData takes the copy. One that's there is from this same update, cut off later on, and stays: by now the data
// can be the new version's.
func saveData() error {
	if _, err := os.Stat(savedDir); err == nil {
		return nil
	}
	partial := savedDir + ".partial"
	if err := os.RemoveAll(partial); err != nil {
		return err
	}
	if err := os.MkdirAll(partial, 0o700); err != nil {
		return err
	}
	for _, folder := range savedFolders() {
		if _, err := os.Stat(folder.path); err != nil {
			continue
		}
		copied := filepath.Join(partial, folder.path)
		if err := os.MkdirAll(copied, 0o700); err != nil {
			return err
		}
		options := folder.rules
		if folder.links {
			options = append(options, "--link-dest="+folder.path+"/")
		}
		if _, err := mirror(folder.path, copied, options...); err != nil {
			os.RemoveAll(partial)
			return err
		}
	}
	syscall.Sync() // it has to survive a power cut that the new version's changes survive
	return os.Rename(partial, savedDir)
}

// restoreData puts the copy back, and the services it describes.
func restoreData() error {
	if _, err := os.Stat(savedDir); err != nil {
		return errNothingSaved
	}
	var units []string
	for _, folder := range savedFolders() {
		copied := filepath.Join(savedDir, folder.path)
		if _, err := os.Stat(copied); err != nil { // the new version made it
			if folder.rules == nil {
				os.RemoveAll(folder.path)
			}
			continue
		}
		options := folder.rules
		if !folder.links { // by content: a change can leave the size and the second the same
			options = append(options, "--checksum")
		}
		changed, err := mirror(copied, folder.path, options...)
		if err != nil {
			return err
		}
		if folder.path == config.UnitsDir {
			units = appUnits(changed)
		}
	}
	syscall.Sync()
	if err := reloadUnits(); err != nil {
		return err
	}
	for _, unit := range units {
		if _, err := os.Stat(filepath.Join(config.UnitsDir, unit)); err != nil {
			unitVerb("stop", unit) // only the new version had it
			continue
		}
		unitVerb("try-restart", unit)
	}
	return nil
}

// appUnits is the services and timers among changed files that run an app, and so have to restart on the old file.
func appUnits(changed []string) []string {
	var units []string
	for _, name := range changed {
		unit, _, _ := strings.Cut(strings.TrimPrefix(name, "deleting "), "/")
		unit = strings.TrimSuffix(unit, ".d")
		runs := strings.HasSuffix(unit, ".service") || strings.HasSuffix(unit, ".timer")
		if runs && strings.HasPrefix(unit, "nook-") && !strings.Contains(unit, "@.") && unit != pageUnit && unit != helperUnit && !slices.Contains(units, unit) {
			units = append(units, unit)
		}
	}
	return units
}

func forgetSavedData() {
	os.RemoveAll(savedDir + ".partial")
	os.RemoveAll(savedDir)
}

// ---- keeping everything else still ----

// Trying is whether a new version is being tried: what changes now could be undone.
func Trying() bool {
	job := savedJob()
	return job != nil && !job.Done && slices.Contains([]Step{StepSave, StepSetup, StepRestart, StepGoBack}, job.Step)
}

// Settled waits until no new version is being tried any more.
func Settled() {
	for Trying() {
		if release, err := holdApps(); err == nil { // waits for as long as the finisher has it
			release()
		}
		if Trying() { // the finisher stopped partway; its service starts again
			pause()
		}
	}
}

// holdApps takes the lock that everything that changes an app takes (core.Lock), waiting for what's going.
func holdApps() (release func(), err error) {
	file, err := os.OpenFile(appLock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		file.Close()
		return nil, err
	}
	return func() { file.Close() }, nil
}
