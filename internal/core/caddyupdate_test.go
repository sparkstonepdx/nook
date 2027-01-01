package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// caddyReleases stands in for the module proxy, the vulnerability database and Caddy's build server.
type caddyReleases struct {
	latest, built string
	known         map[string][]string // version -> its vulnerabilities
	databaseDown  bool
}

func newCaddyReleases(t *testing.T) *caddyReleases {
	t.Helper()
	releases := &caddyReleases{latest: "v2.11.9", built: "v2.11.9", known: map[string][]string{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			fmt.Fprintf(w, `{"Version":%q}`, releases.latest)
		case "/query":
			if releases.databaseDown {
				http.Error(w, "down", http.StatusBadGateway)
				return
			}
			var question struct{ Version string }
			json.NewDecoder(r.Body).Decode(&question)
			var vulns []map[string]string
			for _, id := range releases.known[question.Version] {
				vulns = append(vulns, map[string]string{"id": id})
			}
			json.NewEncoder(w).Encode(map[string]any{"vulns": vulns})
		case "/download":
			io.WriteString(w, fakeCaddy(releases.built))
		}
	}))
	t.Cleanup(server.Close)
	oldLatest, oldQuery, oldDownload := caddyLatestURL, vulnerabilitiesURL, caddyDownload
	caddyLatestURL, vulnerabilitiesURL, caddyDownload = server.URL+"/latest", server.URL+"/query", server.URL+"/download"
	t.Cleanup(func() { caddyLatestURL, vulnerabilitiesURL, caddyDownload = oldLatest, oldQuery, oldDownload })
	return releases
}

func fakeCaddy(version string) string {
	return "#!/bin/sh\ncase \"$1\" in version) echo " + version + " h1:abc;; list-modules) echo dns.providers.cloudflare;; esac\n"
}

var ownBuild = CaddyInfo{Version: "v2.11.7", Held: true, Modules: map[string]bool{"cloudflare": true}}

func TestWaitingCaddy(t *testing.T) {
	releases := newCaddyReleases(t)
	for name, info := range map[string]CaddyInfo{
		"Debian's":                   {Version: "2.6.2", Modules: map[string]bool{"cloudflare": false}},
		"held by someone, no plugin": {Version: "2.6.2", Held: true, Modules: map[string]bool{"cloudflare": false}},
		"already the newest":         {Version: "v2.11.9", Held: true, Modules: map[string]bool{"cloudflare": true}},
	} {
		if waiting, err := waitingCaddy(info); waiting != nil || err != nil {
			t.Errorf("%s: %+v %v", name, waiting, err)
		}
	}
	for _, test := range []struct {
		name     string
		known    map[string][]string
		security bool
	}{
		{"nothing known", nil, false},
		{"fixed in the newest", map[string][]string{"2.11.7": {"GO-1", "GO-2"}, "2.11.9": {"GO-2"}}, true},
		{"not fixed yet", map[string][]string{"2.11.7": {"GO-2"}, "2.11.9": {"GO-2"}}, false},
	} {
		releases.known = test.known
		waiting, err := waitingCaddy(ownBuild)
		if err != nil || waiting == nil || waiting.From != "v2.11.7" || waiting.To != "v2.11.9" || waiting.Security != test.security {
			t.Errorf("%s: %+v %v", test.name, waiting, err)
		}
	}
	releases.databaseDown = true
	if waiting, err := waitingCaddy(ownBuild); waiting == nil || err == nil {
		t.Errorf("without the database the update is still listed, and says so: %+v %v", waiting, err)
	}
}

// caddyServer is a server with nook's own Caddy build, whose systemctl works only for the versions in works.
type caddyServer struct {
	releases *caddyReleases
	dir      string
}

func newCaddyServer(t *testing.T, works ...string) caddyServer {
	t.Helper()
	newNamedServer(t)
	server := caddyServer{releases: newCaddyReleases(t), dir: t.TempDir()}
	oldFile, oldAuto, oldRun, oldProbe := systemFile, systemAuto, systemRun, caddyProbeURL
	systemFile, systemAuto, caddyProbeURL = filepath.Join(server.dir, "system.json"), filepath.Join(server.dir, "auto"), "http://127.0.0.1:1/"
	systemRun = func([]string, string, ...string) (string, error) { return "", nil }
	t.Cleanup(func() { systemFile, systemAuto, systemRun, caddyProbeURL = oldFile, oldAuto, oldRun, oldProbe })
	program := func(name, body string) {
		if err := os.WriteFile(filepath.Join(server.dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	program("caddy", fakeCaddy("v2.11.7"))
	program("apt-mark", "#!/bin/sh\necho caddy\n")
	program("getcap", "#!/bin/sh\n")
	program("systemctl", "#!/bin/sh\n[ \"$1\" = restart ] || exit 0\necho x >> "+server.dir+"/restarts\ncase \"$("+server.dir+"/caddy version)\" in "+strings.Join(works, "*|")+"*) exit 0;; esac\nexit 1\n")
	t.Setenv("PATH", server.dir+":"+os.Getenv("PATH"))
	return server
}

func (s caddyServer) restarts() int {
	b, _ := os.ReadFile(filepath.Join(s.dir, "restarts"))
	return strings.Count(string(b), "x")
}

func TestSystemUpdateInstallsCaddy(t *testing.T) {
	server := newCaddyServer(t, "v2.11.7", "v2.11.9")
	server.releases.known = map[string][]string{"2.11.7": {"GO-1"}}
	SetSystemAuto(true)
	status, err := New(io.Discard).SystemCheck(true)
	if err != nil {
		t.Fatal(err)
	}
	if got := caddyInfo().Version; got != "v2.11.9" || len(status.Packages) != 0 || status.Security != 0 {
		t.Fatalf("runs %s, still waiting: %+v", got, status.Packages)
	}
}

func TestCaddyGoesBack(t *testing.T) {
	server := newCaddyServer(t, "v2.11.7") // the new one doesn't start
	server.releases.known = map[string][]string{"2.11.7": {"GO-1"}}
	SetSystemAuto(true)
	host := New(io.Discard)
	status, err := host.SystemCheck(true)
	if !errors.Is(err, errCaddyWentBack) {
		t.Fatalf("got %v", err)
	}
	if got := caddyInfo().Version; got != "v2.11.7" {
		t.Fatalf("runs %s", got)
	}
	if len(status.Packages) != 1 || !status.Packages[0].WentBack || status.Packages[0].Problem == "" {
		t.Fatalf("doesn't say so: %+v", status.Packages)
	}
	restarts := server.restarts()
	if _, err := host.SystemCheck(true); err != nil || server.restarts() != restarts {
		t.Fatalf("tried the same version again by itself (%v)", err)
	}
	server.releases.latest, server.releases.built = "v2.11.10", "v2.11.10"
	if status, _ := host.SystemCheck(false); status.Packages[0].WentBack || status.Packages[0].Problem != "" {
		t.Fatalf("the next version starts afresh: %+v", status.Packages)
	}
}

func TestCaddyThatStopsAnsweringGoesBack(t *testing.T) {
	newCaddyServer(t, "v2.11.7", "v2.11.9")
	answers := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(answers.Close)
	if caddyProbeURL = answers.URL; !caddyAnswers() {
		t.Fatal("a 404 is an answer")
	}
	host := New(io.Discard)
	if err := host.installCaddyBuild(nil, "", "v2.11.7"); err != nil {
		t.Fatal(err)
	}
	oldWait := caddyAnswerWait
	caddyAnswerWait = 0
	t.Cleanup(func() { caddyAnswerWait = oldWait })
	if err := host.startNewCaddy(true); !errors.Is(err, errCaddyWentBack) || caddyInfo().Version != "v2.11.7" {
		t.Fatalf("got %v, runs %s", err, caddyInfo().Version)
	}
}

func TestBuildServerBehind(t *testing.T) {
	server := newCaddyServer(t, "v2.11.7", "v2.11.9")
	server.releases.built = "v2.11.7"
	host := New(io.Discard)
	host.SystemCheck(false)
	status, err := host.SystemUpdate(false)
	if !errors.Is(err, errNoNewerCaddy) || server.restarts() != 0 {
		t.Fatalf("got %v, %d restarts", err, server.restarts())
	}
	if len(status.Packages) != 1 || status.Packages[0].Problem != "" {
		t.Fatalf("%+v", status.Packages)
	}
}
