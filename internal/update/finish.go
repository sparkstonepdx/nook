package update

// The end of an update: nook's data is saved, the new version brings the server's settings up to date, nook restarts on
// it, and if it doesn't answer the old version comes back with its data. The old version's own program does this, as a
// service of its own (nook-update-finish): the page and the helper are what's being restarted, and either may be what
// doesn't start. The service stays until it's done, so it goes on after the server loses power too.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/rpc"
)

const (
	finisherUnit    = "nook-update-finish.service"
	pageUnit        = "nook-web.service"
	helperUnit      = "nook-helper.service"
	pageSocket      = "nook-web.socket"
	checkUnit       = "nook-update-check.service"
	oldSuffix       = ".nook-old"
	finisherSuffix  = ".nook-finish" // the old program again, under a name that going back doesn't take away
	setupErrorLines = 5
	askTimeout      = 5 * time.Second
)

// vars for tests
var (
	answerWait   = 90 * time.Second // for a version that runs but never answers; one that can't start is known sooner
	lookEvery    = 500 * time.Millisecond
	setUpVersion = func() ([]byte, error) {
		command := exec.Command(config.HostBin, "install", "--upgrade")
		command.Env = append(os.Environ(), HasAppLock+"=1")
		return command.CombinedOutput()
	}
	// armFinisher has the finisher start with the server, whatever happens from here
	armFinisher = func() error {
		if err := config.WriteAtomic(finisherUnitPath(), []byte(finisherUnitText), 0o644); err != nil {
			return err
		}
		if err := reloadUnits(); err != nil {
			return err
		}
		if out, err := exec.Command("systemctl", "enable", finisherUnit).CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %v %s", finisherUnit, err, strings.TrimSpace(string(out)))
		}
		syscall.Sync()
		return nil
	}
	startFinisher = func() error {
		if out, err := exec.Command("systemctl", "start", finisherUnit).CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %v %s", finisherUnit, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	retireFinisher = func() {
		exec.Command("systemctl", "disable", finisherUnit).Run()
		os.Remove(finisherUnitPath())
		reloadUnits()
	}
	finisherRunning = func() bool { return exec.Command("systemctl", "is-active", "--quiet", finisherUnit).Run() == nil }
	restartUnit     = func(unit string) error {
		exec.Command("systemctl", "reset-failed", unit).Run() // it may have used up its starts
		if out, err := exec.Command("systemctl", "restart", unit).CombinedOutput(); err != nil {
			return fmt.Errorf("%v %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	gaveUp        = func(unit string) bool { return exec.Command("systemctl", "is-failed", "--quiet", unit).Run() == nil }
	helperVersion = askHelper
	pageAnswers   = askPage
)

func finisherUnitPath() string { return config.UnitsDir + "/" + finisherUnit }

// Before the page and the helper, so that after a power cut they don't start work on data that may still go back.
const finisherUnitText = `[Unit]
Description=nook update: try the new version, and go back if it doesn't work
After=nook-firewall.service
Before=nook-helper.service nook-web.service

[Service]
Type=exec
ExecStart=` + "/usr/local/sbin/nook-admin" + finisherSuffix + ` update finish
Restart=on-failure
RestartSec=1

[Install]
WantedBy=multi-user.target
`

func pause() { time.Sleep(lookEvery) }

// handOver starts the finisher, then waits for how it went. The helper never hears it: it's restarted before that.
func (r *runningJob) handOver(out io.Writer) error {
	r.begin(StepSave)
	if err := startFinisher(); err != nil {
		err = fmt.Errorf("the last steps couldn't start, so nothing changed: %v", err)
		unitVerb("stop", finisherUnit) // it could have started all the same
		err = r.undoInstall(err)
		r.finish(err)
		return err
	}
	fmt.Fprintln(out, "restarting the dashboard; running sites are not affected")
	r.unlock()
	for {
		job := CurrentJob()
		switch {
		case job == nil || !job.Started.Equal(r.job.Started):
			return nil
		case job.Done && job.Error != "":
			return errors.New(job.Error)
		case job.Done:
			if job.SetupFailed != "" {
				fmt.Fprintf(out, "updating the server's settings failed. To try again: nook-admin install --upgrade\n%s\n", job.SetupFailed)
			}
			fmt.Fprintf(out, "nook %s is running\n", job.To)
			return nil
		}
		pause()
	}
}

// Finish is what the finisher does: `nook-admin update finish`. An error is for its service to try again; an update that
// went back isn't one.
func Finish(out io.Writer) error {
	job := savedJob()
	if job == nil || job.Done {
		retireFinisher()
		return nil
	}
	running := &runningJob{job: *job}
	release, err := holdApps()
	if err != nil {
		return err // the service tries again
	}
	defer release()
	defer retireFinisher()
	if job.Step == StepInstall { // cut off while the programs were being replaced: nothing of the new version ran
		running.end(running.undoInstall(errors.New(stoppedPartway)))
		return nil
	}
	if job.Step == StepGoBack { // it was going back when it was cut off
		fmt.Fprintln(out, running.goBack(out))
		return nil
	}
	if err := running.tryNewVersion(out); err != nil {
		fmt.Fprintf(out, "nook %s didn't work: %v\n", job.To, err)
		running.change(func(job *Job) {
			job.Problem, job.SetupFailed = err.Error(), ""
			job.Step, job.Steps = StepGoBack, append(job.Steps, StepGoBack)
		})
		fmt.Fprintln(out, running.goBack(out))
		return nil
	}
	running.end(nil)
	forgetOldVersion()
	forgetSavedData()
	fmt.Fprintf(out, "nook %s is running\n", job.To)
	return nil
}

func (r *runningJob) tryNewVersion(out io.Writer) error {
	r.begin(StepSave)
	stopNook()
	if err := saveData(); err != nil {
		return fmt.Errorf("couldn't save a copy of nook's data first: %v", err)
	}
	r.begin(StepSetup)
	if text, err := setUpVersion(); err != nil {
		fmt.Fprintf(out, "updating the server's settings failed: %v\n%s\n", err, text)
		r.change(func(job *Job) { job.SetupFailed = lastLines(string(text)+"\n"+err.Error(), setupErrorLines) })
	}
	r.begin(StepRestart)
	return restartOn(r.job.To)
}

// undoInstall puts the programs back before the new ones have run, and gives back why with how that went.
func (r *runningJob) undoInstall(why error) error {
	retireFinisher()
	if err := putOldVersionBack(r.job.From); err != nil {
		return fmt.Errorf("%v (and the old version couldn't be put back: %v)", why, err)
	}
	forgetOldVersion()
	return why
}

// stopNook stops everything of nook's that writes its data, apps aside. The socket goes first: a visit to the dashboard
// would start the page again.
func stopNook() {
	for _, unit := range []string{pageSocket, pageUnit, helperUnit, checkUnit} {
		unitVerb("stop", unit)
	}
}

// goBack puts the old version and its data back, and is how that went, in words for the dashboard.
func (r *runningJob) goBack(out io.Writer) error {
	fail := func(what string, err error) error {
		err = fmt.Errorf("nook %s didn't work (%s), and %s: %v", r.job.To, r.job.Problem, what, err)
		r.end(err)
		return err
	}
	stopNook()
	// without a copy, the new version never ran: it's made before that
	if err := restoreData(); err != nil && !errors.Is(err, errNothingSaved) {
		return fail("the old version's data couldn't be put back", err)
	}
	if err := putOldVersionBack(r.job.From); err != nil {
		return fail("the old version couldn't be put back", err)
	}
	if text, err := setUpVersion(); err != nil { // the old version's own units and settings
		fmt.Fprintf(out, "putting the old settings back failed: %v\n%s\n", err, text)
	}
	if err := restartOn(r.job.From); err != nil {
		return fail("the old version didn't start either", err)
	}
	status := readState()
	status.Current, status.Latest, status.Available = r.job.From, r.job.To, true
	writeState(status)
	r.change(func(job *Job) { job.WentBack = true })
	err := fmt.Errorf("nook %s didn't work on this server, so %s is running again, with its data as it was. What went wrong: %s", r.job.To, r.job.From, r.job.Problem)
	r.end(err)
	forgetOldVersion()
	forgetSavedData()
	return err
}

// restartOn restarts the page and the helper, and is an error unless both then answer, the helper as version.
func restartOn(version string) error {
	for _, unit := range []string{pageUnit, helperUnit} {
		if err := restartUnit(unit); err != nil {
			return fmt.Errorf("%s didn't start: %v", unit, err)
		}
	}
	var last error
	for deadline := time.Now().Add(answerWait); time.Now().Before(deadline); pause() {
		for _, unit := range []string{pageUnit, helperUnit} {
			if gaveUp(unit) {
				return fmt.Errorf("%s keeps stopping", unit)
			}
		}
		running, err := helperVersion()
		if err == nil && running != version {
			err = fmt.Errorf("it's %s", running)
		}
		if err != nil {
			last = fmt.Errorf("%s doesn't answer: %v", helperUnit, err)
			continue
		}
		if err := pageAnswers(); err != nil {
			last = fmt.Errorf("%s doesn't answer: %v", pageUnit, err)
			continue
		}
		return nil
	}
	return last
}

func askHelper() (string, error) {
	answer, err := rpc.Call(config.HelperSocket, rpc.Request{Op: "updateStatus", By: "update"}, askTimeout)
	if err != nil {
		return "", err
	}
	if answer.Error != "" {
		return "", errors.New(answer.Error)
	}
	var status Status
	if err := json.Unmarshal(answer.Data, &status); err != nil {
		return "", err
	}
	return status.Current, nil
}

func askPage() error {
	page := http.Client{Timeout: askTimeout, Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", config.WebSocket)
		},
	}}
	resp, err := page.Get("http://localhost/api/version")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= http.StatusInternalServerError { // it asks for a login, which is an answer
		return errors.New(resp.Status)
	}
	return nil
}

// ---- the old version's programs, kept beside the new ones until those answer ----

func programs() []string { return []string{config.AppBin, config.HostBin} }

// keepOldVersion gives both programs a second name, so they're still there when new ones take their place.
func keepOldVersion(version string) error {
	forgetOldVersion()
	forgetSavedData() // an earlier update's, if neither version started
	if installed := installedVersion(); installed != version {
		return fmt.Errorf("%s is %q, not the %s that's running. Restart nook-helper, then try again", config.HostBin, installed, version)
	}
	for _, program := range programs() {
		if err := os.Link(program, program+oldSuffix); err != nil {
			return err
		}
	}
	return os.Link(config.HostBin, config.HostBin+finisherSuffix)
}

func installedVersion() string {
	out, _ := exec.Command(config.HostBin, "version").Output()
	return strings.TrimSpace(string(out))
}

func putOldVersionBack(version string) error {
	for _, program := range programs() {
		// one that's missing was put back by an earlier try that was cut off
		if err := os.Rename(program+oldSuffix, program); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if installed := installedVersion(); installed != version {
		return fmt.Errorf("%s is %q, not %s", config.HostBin, installed, version)
	}
	return nil
}

func forgetOldVersion() {
	for _, program := range programs() {
		os.Remove(program + oldSuffix)
	}
	os.Remove(config.HostBin + finisherSuffix)
}
