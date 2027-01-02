package update

// What updating nook is doing, step by step. It's saved as it goes, so the dashboard can show it to anyone who opens
// the page, and nook knows where it was when it's stopped partway: the update restarts the very process that runs it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
)

type Step string

const (
	StepBackup   Step = "backup"   // only when backups are set up
	StepDownload Step = "download" // Bytes of Total
	StepCheck    Step = "check"    // its signature, its checksum, and that it runs
	StepInstall  Step = "install"  // both programs swapped for the new ones
	StepSetup    Step = "setup"    // the new version brings its units and config up to date
	StepRestart  Step = "restart"  // the dashboard, then the helper: done once the new helper starts
)

// Job is an update of nook that's going, or the last one.
type Job struct {
	From         string    `json:"from"`
	To           string    `json:"to"`
	Steps        []Step    `json:"steps"` // the ones this update has, in order
	Step         Step      `json:"step"`
	Bytes        int64     `json:"bytes,omitempty"`
	Total        int64     `json:"total,omitempty"`
	Started      time.Time `json:"started"`
	Done         bool      `json:"done,omitempty"`
	Error        string    `json:"error,omitempty"`        // it didn't install
	BackupFailed string    `json:"backupFailed,omitempty"` // it went on without one
	SetupFailed  string    `json:"setupFailed,omitempty"`  // it's installed, but its units or config are the old ones
}

var (
	jobFile  = config.LibDir + "/update-job.json"
	lockFile = config.LibDir + "/update.lock"
)

const saveProgressEvery = 250 * time.Millisecond

var errAlreadyUpdating = errors.New("nook is already updating")

const stoppedPartway = "it stopped before anything was installed. Try again"

// CurrentJob is the update that's going, or the last one: nil when there's been none.
func CurrentJob() *Job {
	job := savedJob()
	if job == nil {
		return nil
	}
	// while it restarts, nothing runs it: the new helper ends it
	if !job.Done && job.Step != StepRestart && !updateRunning() {
		job = savedJob() // it can have ended in between
		if !job.Done && job.Step != StepRestart {
			job.Done, job.Error = true, stoppedPartway
		}
	}
	return job
}

func savedJob() *Job {
	content, err := os.ReadFile(jobFile)
	if err != nil {
		return nil
	}
	var job Job
	if json.Unmarshal(content, &job) != nil {
		return nil
	}
	return &job
}

func saveJob(job Job) {
	content, _ := json.Marshal(job)
	config.WriteAtomic(jobFile, content, 0o644)
}

// afterRestart is what nook does about an unfinished update when it starts, running version.
type afterRestart int

const (
	nothingToDo  afterRestart = iota
	itsDone                   // the restart was the last step
	setUpAgain                // the new version is in place, but it was stopped before its setup was done
	didNotFinish              // the version before is still the one running
)

func (job Job) afterRestart(version string) afterRestart {
	switch {
	case job.Done:
		return nothingToDo
	case job.To != version:
		return didNotFinish
	case job.Step == StepRestart:
		return itsDone
	}
	return setUpAgain
}

// Resume ends an update that the helper's own restart, or anything else, cut off. The helper calls it as it starts.
func Resume(out io.Writer) {
	running, err := lockUpdate()
	if err != nil {
		return // `nook-admin update` is running it
	}
	job := savedJob()
	if job == nil {
		running.unlock()
		return
	}
	running.job = *job
	switch job.afterRestart(Version) {
	case nothingToDo:
		running.unlock()
	case itsDone:
		running.finish(nil)
	case didNotFinish:
		running.finish(errors.New(stoppedPartway))
	case setUpAgain:
		go func() {
			if err := running.setUpAndRestart(out); err != nil {
				fmt.Fprintln(out, err)
			}
		}()
	}
}

// ---- one that's running ----

type runningJob struct {
	lock    *os.File
	mu      sync.Mutex
	job     Job
	savedAt time.Time
}

// startJob is an error when an update is running already, here or in another process.
func startJob(from, to string, withBackup bool) (*runningJob, error) {
	running, err := lockUpdate()
	if err != nil {
		return nil, err
	}
	steps := []Step{StepDownload, StepCheck, StepInstall, StepSetup, StepRestart}
	if withBackup {
		steps = slices.Insert(steps, 0, StepBackup)
	}
	running.job = Job{From: from, To: to, Steps: steps, Step: steps[0], Started: time.Now().UTC()}
	running.change(func(*Job) {})
	return running, nil
}

func (r *runningJob) change(how func(*Job)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	how(&r.job)
	r.savedAt = time.Now()
	saveJob(r.job)
}

func (r *runningJob) begin(step Step) { r.change(func(job *Job) { job.Step = step }) }

func (r *runningJob) finish(err error) {
	r.change(func(job *Job) {
		job.Done = true
		if err != nil {
			job.Error = err.Error()
		}
	})
	r.unlock()
}

// Write counts what's downloaded.
func (r *runningJob) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.job.Bytes += int64(len(p))
	if time.Since(r.savedAt) >= saveProgressEvery {
		r.savedAt = time.Now()
		saveJob(r.job)
	}
	return len(p), nil
}

// ---- who's running it ----

// Locks that belong to the open file, not the process: the helper can ask about one it holds itself. (Linux's
// F_OFD_GETLK and F_OFD_SETLK, which syscall doesn't name.)
const (
	askAboutLock = 36
	takeLock     = 37
)

func lockUpdate() (*runningJob, error) {
	file, err := os.OpenFile(lockFile, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.FcntlFlock(file.Fd(), takeLock, &syscall.Flock_t{Type: syscall.F_WRLCK}); err != nil {
		file.Close()
		return nil, errAlreadyUpdating
	}
	return &runningJob{lock: file}, nil
}

func (r *runningJob) unlock() { r.lock.Close() }

func updateRunning() bool {
	file, err := os.Open(lockFile)
	if err != nil {
		return false
	}
	defer file.Close()
	holder := syscall.Flock_t{Type: syscall.F_WRLCK}
	return syscall.FcntlFlock(file.Fd(), askAboutLock, &holder) == nil && holder.Type != syscall.F_UNLCK
}

// SetupWorked clears a note that the last update's setup failed, when it's been run again by hand.
func SetupWorked() {
	if job := savedJob(); job != nil && job.Done && job.SetupFailed != "" {
		job.SetupFailed = ""
		saveJob(*job)
	}
}

func lastLines(text string, count int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.Join(lines[max(0, len(lines)-count):], "\n")
}
