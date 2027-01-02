package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
)

// fakeServer runs v1.0.0, and v1.1.0 is out. ran is what the update ran, in order, with the step it was at.
type fakeServer struct {
	dir        string
	ran        []string
	setupError error
	badSum     bool
	broken     map[string]bool // versions that don't start
	cutOff     bool            // the finisher starts, but something stops it before it does anything
	data       string          // the folder nook's data is in
	armedOn    []string        // the version in place each time the finisher was set up
	retired    int             // times the finisher took its own service away
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	server := &fakeServer{dir: t.TempDir(), broken: map[string]bool{}}
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	program := fmt.Sprintf("nook_v1.1.0_linux_%s.tar.gz", runtime.GOARCH)
	archive := tarOf(map[string]string{"nook-admin": "#!/bin/sh\necho v1.1.0\n", "nook": "new nook"})
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sum := sha256.Sum256(archive)
		if server.badSum {
			sum[0]++
		}
		sums := []byte(fmt.Sprintf("%x  %s\n", sum, program))
		asset := func(name string) string {
			return fmt.Sprintf(`{"name":%q,"url":"http://%s/%s"}`, name, r.Host, name)
		}
		switch strings.TrimPrefix(r.URL.Path, "/") {
		case "checksums.txt":
			w.Write(sums)
		case "checksums.txt.sig":
			io.WriteString(w, base64.StdEncoding.EncodeToString(ed25519.Sign(private, sums)))
		case program:
			w.Write(archive)
		default:
			fmt.Fprintf(w, `{"tag_name":"v1.1.0","assets":[%s,%s,%s]}`, asset("checksums.txt"), asset("checksums.txt.sig"), asset(program))
		}
	}))
	t.Cleanup(web.Close)

	restore := func(variable *string, value string) {
		before := *variable
		*variable = value
		t.Cleanup(func() { *variable = before })
	}
	restore(&signingPub, base64.StdEncoding.EncodeToString(public))
	restore(&Version, "v1.0.0")
	restore(&jobFile, filepath.Join(server.dir, "job.json"))
	restore(&lockFile, filepath.Join(server.dir, "lock"))
	restore(&stateFile, filepath.Join(server.dir, "update.json"))
	restore(&motdFile, filepath.Join(server.dir, "motd"))
	restore(&config.HostBin, filepath.Join(server.dir, "nook-admin"))
	restore(&config.AppBin, filepath.Join(server.dir, "nook"))
	restore(&savedDir, filepath.Join(server.dir, "saved"))
	restore(&appLock, filepath.Join(server.dir, "app.lock"))
	restore(&config.UpdateEnv, filepath.Join(server.dir, "update.env"))
	os.WriteFile(config.UpdateEnv, []byte("UPDATE_API="+web.URL+"\n"), 0o600)

	os.WriteFile(config.HostBin, []byte("#!/bin/sh\necho v1.0.0\n"), 0o755)
	os.WriteFile(config.AppBin, []byte("old nook"), 0o755)

	oldFolders, oldReload, oldVerb, oldRetire, oldArm := savedFolders, reloadUnits, unitVerb, retireFinisher, armFinisher
	t.Cleanup(func() {
		savedFolders, reloadUnits, unitVerb, retireFinisher, armFinisher = oldFolders, oldReload, oldVerb, oldRetire, oldArm
	})
	server.data = filepath.Join(server.dir, "data")
	os.Mkdir(server.data, 0o755)
	server.write("config", "old")
	savedFolders = func() []savedFolder { return []savedFolder{{path: server.data}} }
	reloadUnits = func() error { return nil }
	unitVerb = func(string, string) error { return nil }
	retireFinisher = func() { server.retired++ }
	armFinisher = func() error { server.armedOn = append(server.armedOn, installed(t)); return nil }

	oldSetup, oldStart, oldRunning, oldRestart, oldGaveUp := setUpVersion, startFinisher, finisherRunning, restartUnit, gaveUp
	oldHelper, oldPage, oldWait, oldEvery := helperVersion, pageAnswers, answerWait, lookEvery
	t.Cleanup(func() {
		setUpVersion, startFinisher, finisherRunning, restartUnit, gaveUp = oldSetup, oldStart, oldRunning, oldRestart, oldGaveUp
		helperVersion, pageAnswers, answerWait, lookEvery = oldHelper, oldPage, oldWait, oldEvery
	})
	lookEvery = time.Millisecond
	note := func(what string) { server.ran = append(server.ran, what+" at "+string(savedJob().Step)) }
	setUpVersion = func() ([]byte, error) {
		note("setup of " + installed(t))
		if installed(t) == "v1.1.0" {
			server.write("config", "new")
			server.write("new-file", "")
		}
		return nil, server.setupError
	}
	startFinisher = func() error {
		if !server.cutOff {
			Finish(io.Discard)
		}
		return nil
	}
	finisherRunning = func() bool { return false }
	restartUnit = func(unit string) error { note(strings.TrimSuffix(unit, ".service")); return nil }
	gaveUp = func(unit string) bool { return unit == helperUnit && server.broken[installed(t)] }
	helperVersion = func() (string, error) { return installed(t), nil }
	pageAnswers = func() error { return nil }
	return server
}

func tarOf(files map[string]string) []byte {
	var packed bytes.Buffer
	zip := gzip.NewWriter(&packed)
	archive := tar.NewWriter(zip)
	for name, body := range files {
		archive.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		io.WriteString(archive, body)
	}
	archive.Close()
	zip.Close()
	return packed.Bytes()
}

func installed(t *testing.T) string {
	t.Helper()
	version, err := exec.Command(config.HostBin, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(version))
}

func (s *fakeServer) leftovers() []string {
	var left []string
	for _, pattern := range []string{"*" + oldSuffix, "*" + finisherSuffix, "saved*"} {
		found, _ := filepath.Glob(filepath.Join(s.dir, pattern))
		left = append(left, found...)
	}
	return left
}

func (s *fakeServer) write(name, text string) {
	os.WriteFile(filepath.Join(s.data, name), []byte(text), 0o600)
}

// config is what nook's data says, with anything the new version added.
func (s *fakeServer) config() string {
	text, _ := os.ReadFile(filepath.Join(s.data, "config"))
	if _, err := os.Stat(filepath.Join(s.data, "new-file")); err == nil {
		return string(text) + " and a new file"
	}
	return string(text)
}

func needsRsync(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("rsync"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("these have to run somewhere")
		}
		t.Skip("rsync isn't installed")
	}
}

func TestUpdateStepByStep(t *testing.T) {
	needsRsync(t)
	server := newFakeServer(t)
	backup := func() error {
		server.ran = append(server.ran, "backup at "+string(savedJob().Step))
		if _, err := startJob("v1.0.0", "v1.1.0", false); !errors.Is(err, errAlreadyUpdating) {
			t.Errorf("a second update began: %v", err)
		}
		if job := CurrentJob(); job.Done {
			t.Errorf("one that's going looks stopped: %+v", job)
		}
		return errors.New("no space")
	}
	if err := Apply(io.Discard, false, backup); err != nil {
		t.Fatal(err)
	}
	if want := []string{"backup at backup", "setup of v1.1.0 at setup", "nook-web at restart", "nook-helper at restart"}; !slices.Equal(server.ran, want) {
		t.Fatalf("ran %q", server.ran)
	}
	job := CurrentJob()
	if !job.Done || job.Error != "" || job.BackupFailed != "no space" || job.Total == 0 || job.Bytes != job.Total || job.Steps[0] != StepBackup {
		t.Fatalf("%+v", job)
	}
	if got := server.config(); got != "new and a new file" || server.retired != 1 {
		t.Fatalf("its data is %q, retired %d times", got, server.retired)
	}
	if !slices.Equal(server.armedOn, []string{"v1.0.0"}) {
		t.Fatalf("nothing watched the new version from the start: %q", server.armedOn)
	}
	if installed(t) != "v1.1.0" || len(server.leftovers()) != 0 {
		t.Fatalf("runs %s, left %q", installed(t), server.leftovers())
	}
}

func TestUpdateGoesBack(t *testing.T) {
	needsRsync(t)
	for name, breakIt := range map[string]func(*fakeServer){
		"the helper keeps stopping": func(server *fakeServer) { server.broken["v1.1.0"] = true },
		"the page never answers": func(server *fakeServer) {
			answerWait = 20 * time.Millisecond
			pageAnswers = func() error {
				if installed(t) == "v1.1.0" {
					return errors.New("no answer")
				}
				answerWait = time.Minute // the old one gets its time
				return nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := newFakeServer(t)
			breakIt(server)
			if err := Apply(io.Discard, false, nil); err == nil || !strings.Contains(err.Error(), "v1.0.0 is running again") {
				t.Fatalf("said %v", err)
			}
			want := []string{"setup of v1.1.0 at setup", "nook-web at restart", "nook-helper at restart", "setup of v1.0.0 at goBack", "nook-web at goBack", "nook-helper at goBack"}
			if !slices.Equal(server.ran, want) {
				t.Fatalf("ran %q", server.ran)
			}
			job := CurrentJob()
			if !job.Done || !job.WentBack || job.Error == "" || job.Steps[len(job.Steps)-1] != StepGoBack {
				t.Fatalf("%+v", job)
			}
			if page, _ := os.ReadFile(config.AppBin); installed(t) != "v1.0.0" || string(page) != "old nook" || len(server.leftovers()) != 0 {
				t.Fatalf("runs %s and %q, left %q", installed(t), page, server.leftovers())
			}
			if got := server.config(); got != "old" {
				t.Fatalf("its data is %q", got)
			}
			if status := readState(); status.Latest != "v1.1.0" || !status.Available {
				t.Fatalf("it isn't offered again: %+v", status)
			}
		})
	}
}

func TestNeitherVersionStarts(t *testing.T) {
	needsRsync(t)
	server := newFakeServer(t)
	server.broken["v1.0.0"], server.broken["v1.1.0"] = true, true
	Apply(io.Discard, false, nil)
	if job := CurrentJob(); !job.Done || job.WentBack || !strings.Contains(job.Error, "didn't start either") {
		t.Fatalf("%+v", job)
	}
}

func TestProgramsChangedByHand(t *testing.T) {
	server := newFakeServer(t)
	os.WriteFile(config.HostBin, []byte("#!/bin/sh\necho v1.0.5\n"), 0o755)
	if err := Apply(io.Discard, false, nil); err == nil || installed(t) != "v1.0.5" || len(server.leftovers()) != 0 {
		t.Fatalf("kept a version that isn't the one running: %v", err)
	}
}

func TestUpdateThatIsRefused(t *testing.T) {
	needsRsync(t)
	server := newFakeServer(t)
	server.badSum = true
	if err := Apply(io.Discard, false, nil); err == nil {
		t.Fatal("installed a download that doesn't match")
	}
	job := CurrentJob()
	if !job.Done || job.Step != StepCheck || job.Error == "" || len(server.ran) != 0 || installed(t) != "v1.0.0" {
		t.Fatalf("%+v, ran %q", job, server.ran)
	}
	server.badSum = false
	if err := Apply(io.Discard, false, nil); err != nil {
		t.Fatalf("trying again: %v", err)
	}
}

func TestUpdateCutOff(t *testing.T) {
	needsRsync(t)
	for _, test := range []struct {
		step    Step
		running string // the version that starts afterwards
		want    afterRestart
	}{
		{StepBackup, "v1.0.0", didNotFinish}, {StepDownload, "v1.0.0", didNotFinish}, {StepCheck, "v1.0.0", didNotFinish}, {StepInstall, "v1.0.0", didNotFinish},
		{StepInstall, "v1.1.0", finishIt}, {StepSetup, "v1.1.0", finishIt}, {StepGoBack, "v1.1.0", finishIt},
		{StepSave, "v1.1.0", finishIt}, {StepRestart, "v1.1.0", finishIt}, {StepGoBack, "v1.0.0", finishIt},
	} {
		if got := (Job{To: "v1.1.0", Step: test.step}).afterRestart(test.running); got != test.want {
			t.Errorf("%s, then %s starts: %d", test.step, test.running, got)
		}
	}

	server := newFakeServer(t)
	cutOff := func(step Step) {
		running, err := startJob("v1.0.0", "v1.1.0", false)
		if err != nil {
			t.Fatal(err)
		}
		running.begin(step)
		running.unlock() // the process is gone
	}
	cutOff(StepDownload)
	if job := CurrentJob(); !job.Done || job.Error != stoppedPartway {
		t.Fatalf("still looks like it's going: %+v", job)
	}
	Resume(io.Discard)
	if job := savedJob(); !job.Done || job.Error != stoppedPartway || len(server.ran) != 0 {
		t.Fatalf("%+v, ran %q", job, server.ran)
	}

	// stopped after the new version was put in place: it's finished when that starts
	server.cutOff = true
	running, err := startJob("v1.0.0", "v1.1.0", false)
	if err != nil {
		t.Fatal(err)
	}
	release, token, _ := latest()
	if err := running.install(io.Discard, release, token); err != nil {
		t.Fatal(err)
	}
	running.unlock()
	server.cutOff = false
	Version = "v1.1.0"
	Resume(io.Discard)
	if job := CurrentJob(); !job.Done || job.Error != "" || len(server.ran) != 3 || len(server.leftovers()) != 0 {
		t.Fatalf("%+v, ran %q, left %q", job, server.ran, server.leftovers())
	}
}

func TestSetupThatFails(t *testing.T) {
	needsRsync(t)
	server := newFakeServer(t)
	server.setupError = errors.New("exit status 1")
	if err := Apply(io.Discard, false, nil); err != nil {
		t.Fatal(err)
	}
	if job := CurrentJob(); !job.Done || job.Error != "" || job.SetupFailed != "exit status 1" {
		t.Fatalf("%+v", job)
	}
	SetupWorked()
	if job := CurrentJob(); job.SetupFailed != "" {
		t.Fatalf("still says so after it was run again: %+v", job)
	}
}
