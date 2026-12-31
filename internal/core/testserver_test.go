package core

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/configtest"
)

// testServer is a nook server under a test's own folder, with stand-ins for systemctl and caddy on PATH. The real
// `nook` binary packs and reads the apps' files, as this user.
type testServer struct {
	t   *testing.T
	dir string // the stand-ins' switches and log
}

var builtNook struct {
	once sync.Once
	body []byte
	err  error
}

func nookBinary(t *testing.T) []byte {
	builtNook.once.Do(func() {
		path := filepath.Join(t.TempDir(), "nook")
		if out, err := exec.Command("go", "build", "-o", path, "github.com/sparkstonepdx/nook/cmd/nook").CombinedOutput(); err != nil {
			builtNook.err = fmt.Errorf("%v\n%s", err, out)
			return
		}
		builtNook.body, builtNook.err = os.ReadFile(path)
	})
	if builtNook.err != nil {
		t.Fatal(builtNook.err)
	}
	return builtNook.body
}

func newTestServer(t *testing.T) *testServer {
	return newTestServerAt(t, t.TempDir(), t.TempDir())
}

// newTestServerAt is a testServer in folders of the test's choice, which can have an earlier run's files in them.
func newTestServerAt(t *testing.T, root, dir string) *testServer {
	binary := nookBinary(t)
	configtest.At(t, root)
	server := &testServer{t: t, dir: dir}
	for _, folder := range []string{config.CaddyAppsDir, config.AppsDir, config.LogDir, config.WWWDir, config.StateDir, config.UnitsDir, config.PublishDir, filepath.Dir(config.AppBin), filepath.Dir(config.LockFile)} {
		os.MkdirAll(folder, 0o755)
	}
	server.write(config.ConfigFile, "BASE_DOMAIN=example.com\nPORT_MIN=20000\nPORT_MAX=29999\n")
	os.WriteFile(config.AppBin, binary, 0o755)

	server.set("run", "first-run")
	server.set("reload-exit", "0")
	server.set("validate-exit", "0")
	server.script("systemctl", `echo "$*" >> `+server.dir+`/calls
case "$*" in
  "show "*caddy.service*) echo Names=caddy.service; echo "InvocationID=$(cat `+server.dir+`/run)"; echo ActiveState=active;;
  "restart caddy") echo "after-$(cat `+server.dir+`/run)" > `+server.dir+`/run;;
  "reload caddy")
    if [ -p `+server.dir+`/reloading ]; then echo > `+server.dir+`/reloading; cat `+server.dir+`/go-on; fi
    exit "$(cat `+server.dir+`/reload-exit)";;
esac`)
	server.script("caddy", `case "$1" in validate) exit "$(cat `+server.dir+`/validate-exit)";; version) echo v2.6.2;; esac`)
	for _, name := range []string{"nft", "ss", "useradd", "userdel", "pkill", "journalctl"} {
		server.script(name, "exit 0")
	}
	t.Setenv("PATH", server.dir+":"+os.Getenv("PATH"))

	lock, certs, dns, dropIn, tls, units, scratch, account, user := lockFile, certsFile, dnsEnvFile, caddyDNSDropIn, tlsCaddy, unitsDir, storeScratch, appAccount, asUser
	t.Cleanup(func() {
		lockFile, certsFile, dnsEnvFile, caddyDNSDropIn, tlsCaddy, unitsDir, storeScratch, appAccount, asUser = lock, certs, dns, dropIn, tls, units, scratch, account, user
	})
	lockFile, certsFile, dnsEnvFile = config.LockFile, filepath.Join(server.dir, "certs.json"), filepath.Join(server.dir, "dns.env")
	caddyDNSDropIn, tlsCaddy = filepath.Join(server.dir, "dns.conf"), filepath.Join(config.CaddyDir, "nook-tls.caddy")
	unitsDir, storeScratch = config.UnitsDir, config.LibDir
	for path, moved := range map[*string]string{
		&appTokensFile: filepath.Join(server.dir, "app-tokens.json"), &appTokensUsedFile: filepath.Join(server.dir, "app-tokens-used.json"),
		&serverNamesFile: filepath.Join(server.dir, "server-names.json"), &tokenSpecsDir: config.StateDir, &certLimitsFile: filepath.Join(server.dir, "cert-limits.json"),
	} {
		original := *path
		*path = moved
		t.Cleanup(func() { *path = original })
	}
	asUser = func(*AppUser) *syscall.SysProcAttr { return nil }
	appAccount = func(app string) (int, int, error) {
		if !fileExists(filepath.Join(config.AppsDir, app)) {
			return 0, 0, fmt.Errorf("no user nook-%s", app)
		}
		return os.Getuid(), os.Getgid(), nil
	}
	return server
}

func (s *testServer) write(path, text string) {
	s.t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *testServer) script(name, body string) {
	os.WriteFile(filepath.Join(s.dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755)
}

func (s *testServer) set(name, value string) { s.write(filepath.Join(s.dir, name), value) }

// calls counts the systemctl calls that were exactly this.
func (s *testServer) calls(call string) int {
	log, _ := os.ReadFile(filepath.Join(s.dir, "calls"))
	n := 0
	for _, line := range strings.Split(string(log), "\n") {
		if line == call {
			n++
		}
	}
	return n
}

// app makes an app that may use the default domain's subdomains.
func (s *testServer) app(name string) {
	for _, folder := range []string{"sites", "builds", "data"} {
		os.MkdirAll(filepath.Join(config.AppsDir, name, folder), 0o755)
	}
	grants, _ := os.ReadFile(config.GrantsFile)
	s.write(config.GrantsFile, string(grants)+name+" sub example.com\n")
}

// deploy swaps a new folder in, as `nook site deploy` does. files is name, content, name, content.
func (s *testServer) deploy(app, site string, files ...string) {
	s.t.Helper()
	sites := filepath.Join(config.AppsDir, app, "sites")
	staged := filepath.Join(sites, ".new-"+site)
	os.Mkdir(staged, 0o755)
	for i := 0; i < len(files); i += 2 {
		mode := os.FileMode(0o644)
		if files[i] == "run" {
			mode = 0o755
		}
		os.WriteFile(filepath.Join(staged, files[i]), []byte(files[i+1]), mode)
	}
	old := filepath.Join(sites, ".old-"+site)
	os.Rename(filepath.Join(sites, site), old)
	if err := os.Rename(staged, filepath.Join(sites, site)); err != nil {
		s.t.Fatal(err)
	}
	os.RemoveAll(old)
}

func (s *testServer) sync(app string) (string, error) {
	var out bytes.Buffer
	err := New(&out).Sync(app)
	return out.String(), err
}

func (s *testServer) mustSync(app string) string {
	s.t.Helper()
	out, err := s.sync(app)
	if err != nil {
		s.t.Fatalf("sync %s: %v\n%s", app, err, out)
	}
	return out
}

func (s *testServer) site(app, name string) SiteInfo {
	s.t.Helper()
	for _, info := range New(&bytes.Buffer{}).Overview()["apps"].([]AppInfo) {
		for _, site := range info.Sites {
			if info.Name == app && site.Name == name {
				return site
			}
		}
	}
	s.t.Fatalf("the dashboard doesn't show %s/%s", app, name)
	return SiteInfo{}
}
