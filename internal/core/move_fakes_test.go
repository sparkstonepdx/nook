package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// useMoveFiles keeps the move's files, and everything that would reach systemd, inside dir.
func useMoveFiles(t *testing.T, dir string) {
	t.Helper()
	oldMove, oldPair, oldBackupID, oldGate, oldGuard := moveFile, pairFile, backupIDFile, moveGateDir, startThawGuard
	moveFile, pairFile = filepath.Join(dir, "move.json"), filepath.Join(dir, "pair.json")
	backupIDFile, moveGateDir = filepath.Join(dir, "backup-id"), filepath.Join(dir, "units")
	startThawGuard = func() error { return nil }
	t.Cleanup(func() {
		moveFile, pairFile, backupIDFile, moveGateDir, startThawGuard = oldMove, oldPair, oldBackupID, oldGate, oldGuard
	})
}

const waitForTest = 10 * time.Second

// oneAppServer is a server with one app, blog, and backups set up, with stand-ins for restic and systemctl.
type oneAppServer struct {
	t          *testing.T
	dir        string
	resticLog  string
	systemdLog string
}

func newOneAppServer(t *testing.T) *oneAppServer {
	t.Helper()
	s := &oneAppServer{t: t, resticLog: fakeRestic(t)}
	s.dir = filepath.Dir(s.resticLog)
	s.systemdLog = filepath.Join(s.dir, "systemctl-calls")
	s.write("backup.env", "BACKUP_REPO=s3:https://r2.example/b/nook\nAWS_ACCESS_KEY_ID=K\nAWS_SECRET_ACCESS_KEY=S\nRESTIC_PASSWORD=pw\n")
	s.write("pair.json", "")
	writePair(pairState{Hash: pairHash("code"), Expires: time.Now().Add(time.Hour).Unix()})
	bin := filepath.Join(s.dir, "bin")
	os.MkdirAll(bin, 0o755)
	s.write("bin/systemctl", "#!/bin/sh\necho \"$*\" >> "+s.systemdLog+"\n[ ! -e "+s.dir+"/systemctl-fails ]\n")
	os.Chmod(filepath.Join(bin, "systemctl"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	home := filepath.Join(s.dir, "home")
	os.MkdirAll(filepath.Join(home, "data"), 0o755)
	oldList, oldLookup := listApps, lookupApp
	listApps = func() []string { return []string{"blog"} }
	lookupApp = func(app string) (*AppUser, error) {
		return &AppUser{Name: app, Home: home, UID: os.Getuid(), GID: os.Getgid()}, nil
	}
	t.Cleanup(func() { listApps, lookupApp = oldList, oldLookup })
	return s
}

func (s *oneAppServer) write(name, text string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.dir, name), []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *oneAppServer) read(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

// resticDoes adds shell to the stand-in for restic, run on every backup.
func (s *oneAppServer) resticDoes(shell string) {
	s.t.Helper()
	script := s.read(resticBin)
	script = strings.Replace(script, "case \"$1\" in\n", "[ \"$1\" = backup ] && { "+shell+"; }\ncase \"$1\" in\n", 1)
	if err := os.WriteFile(resticBin, []byte(script), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

// holdBackup makes each backup say when it starts, and wait to be let go.
func (s *oneAppServer) holdBackup() (started func(), letGo func()) {
	s.t.Helper()
	startedFile, goFile := filepath.Join(s.dir, "started"), filepath.Join(s.dir, "go")
	s.resticDoes("touch " + startedFile + "; while [ ! -e " + goFile + " ]; do sleep 0.01; done")
	s.t.Cleanup(func() { os.WriteFile(goFile, nil, 0o644) })
	return func() { s.waitUntil("the backup starts", func() bool { return fileExists(startedFile) }) },
		func() { s.write("go", "") }
}

func (s *oneAppServer) waitUntil(what string, done func() bool) {
	s.t.Helper()
	for deadline := time.Now().Add(waitForTest); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			s.t.Fatalf("waited too long until %s", what)
		}
	}
}

// appsRun says whether the last thing asked of systemd was to start blog or to stop it.
func (s *oneAppServer) appsRun() bool {
	calls := s.read(s.systemdLog)
	return strings.LastIndex(calls, "start nook-sync@blog.path") > strings.LastIndex(calls, "stop nook-sync@blog.path")
}

func (s *oneAppServer) wantState(want moveState) {
	s.t.Helper()
	if got := readMoveState(); got != want {
		s.t.Fatalf("the state is %s, want %s", got, want)
	}
}

func (s *oneAppServer) step(step string) error {
	_, err := New(&strings.Builder{}).PairStep("code", step)
	return err
}

func (s *oneAppServer) mustStep(step string) {
	s.t.Helper()
	if err := s.step(step); err != nil {
		s.t.Fatalf("%s: %v", step, err)
	}
}
