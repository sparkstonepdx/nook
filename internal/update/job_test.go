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
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/config"
)

// fakeServer runs v1.0.0, and v1.1.0 is out. ran is what the update ran, in order, with the step it was at.
type fakeServer struct {
	dir        string
	ran        []string
	setupError error
	badSum     bool
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	server := &fakeServer{dir: t.TempDir()}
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
	restore(&config.UpdateEnv, filepath.Join(server.dir, "update.env"))
	os.WriteFile(config.UpdateEnv, []byte("UPDATE_API="+web.URL+"\n"), 0o600)

	runs := func(what string, result *error) func() ([]byte, error) {
		return func() ([]byte, error) {
			server.ran = append(server.ran, what+" at "+string(savedJob().Step))
			return nil, *result
		}
	}
	var works error
	oldSetup, oldPage, oldHelper := setUpNewVersion, restartPage, restartHelper
	setUpNewVersion, restartPage, restartHelper = runs("setup", &server.setupError), runs("page", &works), runs("helper", &works)
	t.Cleanup(func() { setUpNewVersion, restartPage, restartHelper = oldSetup, oldPage, oldHelper })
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
	content, _ := os.ReadFile(config.HostBin)
	return string(content)
}

func TestUpdateStepByStep(t *testing.T) {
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
	if want := []string{"backup at backup", "setup at setup", "page at restart", "helper at restart"}; !slices.Equal(server.ran, want) {
		t.Fatalf("ran %q", server.ran)
	}
	job := CurrentJob()
	if job.Done || job.Step != StepRestart || job.BackupFailed != "no space" || job.Total == 0 || job.Bytes != job.Total || job.Steps[0] != StepBackup {
		t.Fatalf("before the restart: %+v", job)
	}
	if !strings.Contains(installed(t), "v1.1.0") {
		t.Fatal("not installed")
	}
	Version = "v1.1.0" // the new helper starts
	Resume(io.Discard)
	if job := CurrentJob(); !job.Done || job.Error != "" {
		t.Fatalf("after it: %+v", job)
	}
}

func TestUpdateThatIsRefused(t *testing.T) {
	server := newFakeServer(t)
	server.badSum = true
	if err := Apply(io.Discard, false, nil); err == nil {
		t.Fatal("installed a download that doesn't match")
	}
	job := CurrentJob()
	if !job.Done || job.Step != StepCheck || job.Error == "" || len(server.ran) != 0 || installed(t) != "" {
		t.Fatalf("%+v, ran %q", job, server.ran)
	}
	server.badSum = false
	if err := Apply(io.Discard, false, nil); err != nil {
		t.Fatalf("trying again: %v", err)
	}
}

func TestUpdateCutOff(t *testing.T) {
	for _, test := range []struct {
		step    Step
		running string // the version that starts afterwards
		want    afterRestart
	}{
		{StepBackup, "v1.0.0", didNotFinish}, {StepDownload, "v1.0.0", didNotFinish}, {StepCheck, "v1.0.0", didNotFinish}, {StepInstall, "v1.0.0", didNotFinish},
		{StepInstall, "v1.1.0", setUpAgain}, {StepSetup, "v1.1.0", setUpAgain},
		{StepRestart, "v1.1.0", itsDone},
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

	cutOff(StepSetup)
	Version = "v1.1.0"
	restarted := make(chan bool)
	restartHelper = func() ([]byte, error) { close(restarted); return nil, nil }
	Resume(io.Discard)
	<-restarted
	if want := []string{"setup at setup", "page at restart"}; !slices.Equal(server.ran, want) {
		t.Fatalf("ran %q", server.ran)
	}
}

func TestSetupThatFails(t *testing.T) {
	server := newFakeServer(t)
	server.setupError = errors.New("exit status 1")
	if err := Apply(io.Discard, false, nil); err != nil {
		t.Fatal(err)
	}
	Version = "v1.1.0"
	Resume(io.Discard)
	if job := CurrentJob(); !job.Done || job.Error != "" || job.SetupFailed != "exit status 1" {
		t.Fatalf("%+v", job)
	}
	SetupWorked()
	if job := CurrentJob(); job.SetupFailed != "" {
		t.Fatalf("still says so after it was run again: %+v", job)
	}
}
