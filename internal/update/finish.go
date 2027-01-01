package update

// The end of an update: the new version brings the server's settings up to date, nook restarts on it, and if it
// doesn't answer the old version comes back. The old version's own program does this, as a service of its own
// (nook-update-finish): the page and the helper are what's being restarted, and either may be what doesn't start.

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
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/rpc"
)

const (
	finisherUnit    = "nook-update-finish.service"
	pageUnit        = "nook-web.service"
	helperUnit      = "nook-helper.service"
	oldSuffix       = ".nook-old"
	setupErrorLines = 5
	askTimeout      = 5 * time.Second
)

// vars for tests
var (
	answerWait    = 90 * time.Second // for a version that runs but never answers; one that can't start is known sooner
	lookEvery     = 500 * time.Millisecond
	setUpVersion  = func() ([]byte, error) { return exec.Command(config.HostBin, "install", "--upgrade").CombinedOutput() }
	startFinisher = func() error {
		program := config.HostBin + oldSuffix
		if _, err := os.Stat(program); err != nil { // nothing to go back to, but the rest can still be done
			program = config.HostBin
		}
		out, err := exec.Command("systemd-run", "--quiet", "--collect", "--unit="+finisherUnit, "--property=Type=exec", program, "update", "finish").CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemd-run: %v %s", err, strings.TrimSpace(string(out)))
		}
		return nil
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

// handOver starts the finisher, then waits for how it went. The helper never hears it: it's restarted before that.
func (r *runningJob) handOver(out io.Writer) error {
	r.begin(StepSetup)
	if err := startFinisher(); err != nil {
		err = fmt.Errorf("the last steps couldn't start, so nothing changed: %v", err)
		if back := putOldVersionBack(); back != nil {
			err = fmt.Errorf("%v (and the old version couldn't be put back: %v)", err, back)
		}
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
		time.Sleep(lookEvery)
	}
}

// Finish is what the finisher does: `nook-admin update finish`.
func Finish(out io.Writer) error {
	job := savedJob()
	if job == nil || job.Done {
		return nil
	}
	running := &runningJob{job: *job}
	if job.Step == StepGoBack { // it was going back when it was cut off
		return running.goBack(out)
	}
	running.begin(StepSetup)
	if text, err := setUpVersion(); err != nil {
		fmt.Fprintf(out, "updating the server's settings failed: %v\n%s\n", err, text)
		running.change(func(job *Job) { job.SetupFailed = lastLines(string(text)+"\n"+err.Error(), setupErrorLines) })
	}
	running.begin(StepRestart)
	if err := restartOn(job.To); err != nil {
		fmt.Fprintf(out, "nook %s didn't work: %v\n", job.To, err)
		running.change(func(job *Job) {
			job.Problem, job.SetupFailed = err.Error(), ""
			job.Step, job.Steps = StepGoBack, append(job.Steps, StepGoBack)
		})
		return running.goBack(out)
	}
	running.finish(nil)
	forgetOldVersion()
	fmt.Fprintf(out, "nook %s is running\n", job.To)
	return nil
}

func (r *runningJob) goBack(out io.Writer) error {
	fail := func(what string, err error) error {
		err = fmt.Errorf("nook %s didn't work (%s), and %s: %v", r.job.To, r.job.Problem, what, err)
		r.finish(err)
		return err
	}
	if err := putOldVersionBack(); err != nil {
		return fail("the old version couldn't be put back", err)
	}
	if text, err := setUpVersion(); err != nil { // the old version's own units and settings
		fmt.Fprintf(out, "putting the old settings back failed: %v\n%s\n", err, text)
	}
	if err := restartOn(r.job.From); err != nil {
		return fail("the old version didn't start either", err)
	}
	return r.wentBack()
}

func (r *runningJob) wentBack() error {
	status := readState()
	status.Current, status.Latest, status.Available = r.job.From, r.job.To, true
	writeState(status)
	r.change(func(job *Job) { job.WentBack = true })
	err := fmt.Errorf("nook %s didn't work on this server, so %s is running again. What went wrong: %s", r.job.To, r.job.From, r.job.Problem)
	r.finish(err)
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
	for deadline := time.Now().Add(answerWait); time.Now().Before(deadline); time.Sleep(lookEvery) {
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
	if installed, err := exec.Command(config.HostBin, "version").Output(); err != nil || strings.TrimSpace(string(installed)) != version {
		return fmt.Errorf("%s is %q, not the %s that's running. Restart nook-helper, then try again", config.HostBin, strings.TrimSpace(string(installed)), version)
	}
	for _, program := range programs() {
		if err := os.Link(program, program+oldSuffix); err != nil {
			return err
		}
	}
	return nil
}

func putOldVersionBack() error {
	for _, program := range programs() {
		err := os.Rename(program+oldSuffix, program)
		if err != nil && !(os.IsNotExist(err) && oldVersionIsBack(program)) {
			return err
		}
	}
	return nil
}

// oldVersionIsBack is whether an earlier try, cut off partway, already put this program back.
func oldVersionIsBack(program string) bool {
	if program != config.AppBin {
		return false
	}
	_, err := os.Stat(config.HostBin + oldSuffix)
	return err == nil
}

func forgetOldVersion() {
	for _, program := range programs() {
		os.Remove(program + oldSuffix)
	}
}
