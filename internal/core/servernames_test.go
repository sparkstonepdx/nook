package core

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/configtest"
	"github.com/sparkstonepdx/nook/internal/grants"
)

// namedServer is a server at old.example under the test's own folder, with stand-ins for systemctl and caddy on PATH,
// and one app, notes, with its login on and no sites. Its web server takes any config until takes(false).
type namedServer struct {
	t       *testing.T
	refuses string // the web server says no while this file is there
}

func newNamedServer(t *testing.T) *namedServer {
	root := configtest.Under(t)
	bin := t.TempDir()
	server := &namedServer{t: t, refuses: filepath.Join(bin, "refuses")}
	for name, body := range map[string]string{
		"caddy": `case "$1" in validate) test ! -e ` + server.refuses + `;; version) echo v2.6.2;; esac`, "systemctl": "exit 0", "nft": "exit 0", "journalctl": "exit 0",
	} {
		os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	for path, moved := range map[*string]string{
		&lockFile: config.LockFile, &serverNamesFile: filepath.Join(config.LibDir, "server-names.json"), &tokenSpecsDir: config.StateDir,
		&certsFile: filepath.Join(root, "certs.json"), &tlsCaddy: filepath.Join(root, "tls.caddy"), &linkDir: filepath.Join(root, "link"),
		&linksFile: filepath.Join(root, "links.json"), &appTokensFile: filepath.Join(root, "app-tokens.json"),
		&moveFile: filepath.Join(root, "move.json"),
	} {
		original := *path
		*path = moved
		t.Cleanup(func() { *path = original })
	}
	account, user, kick := appAccount, asUser, helperLinksChanged
	t.Cleanup(func() { appAccount, asUser, helperLinksChanged = account, user, kick })
	appAccount = func(string) (int, int, error) { return os.Getuid(), os.Getgid(), nil }
	asUser = func(*AppUser) *syscall.SysProcAttr { return nil }
	helperLinksChanged = func() error { return nil }

	for _, folder := range []string{filepath.Join(config.AppsDir, "notes", "sites"), config.StateDir, config.LibDir, config.CaddyAppsDir} {
		os.MkdirAll(folder, 0o755)
	}
	for path, text := range map[string]string{
		config.ConfigFile: "BASE_DOMAIN=old.example\nSSH_HOST=192.0.2.1\n", config.GrantsFile: "notes sub old.example\n",
		config.DashboardEnv: "DASHBOARD_HOST=admin.old.example\n", loginPath("notes"): "on\n", config.Caddyfile: "",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return server
}

func (server *namedServer) takes(anything bool) {
	if anything {
		os.Remove(server.refuses)
		return
	}
	os.WriteFile(server.refuses, nil, 0o600)
}

// published is whether a sync of the app has gone through since the last call.
func (server *namedServer) published() bool {
	file := filepath.Join(config.CaddyAppsDir, "notes.caddy")
	_, err := os.Stat(file)
	os.Remove(file)
	return err == nil
}

func (server *namedServer) granted() string {
	content, _ := os.ReadFile(config.GrantsFile)
	return strings.TrimSpace(string(content))
}

func TestDefaultDomainCanBeTriedAgain(t *testing.T) {
	server := newNamedServer(t)
	server.takes(false)
	var out bytes.Buffer
	if err := New(&out).SetDefaultDomain("new.example"); err == nil {
		t.Fatal("a change that failed was reported as done")
	}
	if !strings.Contains(out.String(), "under old.example") || !strings.Contains(out.String(), "change the default domain to new.example again") {
		t.Errorf("said:\n%s", out.String())
	}
	if unfinished := New(&out).Domains()["baseDomainUnfinished"]; unfinished != true {
		t.Error("the dashboard doesn't know it isn't finished")
	}
	server.takes(true)
	if err := New(&out).SetDefaultDomain("new.example"); err != nil {
		t.Fatal(err)
	}
	if !server.published() {
		t.Error("asking again did nothing: the apps are still at the old domain")
	}
	if server.granted() != "notes sub new.example" {
		t.Errorf("grants: %s", server.granted())
	}
	if New(&out).Domains()["baseDomainUnfinished"] != false {
		t.Error("still shown as unfinished")
	}
	// finished: asking for the same domain does nothing
	if err := New(&out).SetDefaultDomain("new.example"); err != nil || server.published() {
		t.Errorf("a finished change ran again (%v)", err)
	}
}

// The helper stopped between saving the new domain and moving the grants and apps to it.
func TestDefaultDomainCutShort(t *testing.T) {
	server := newNamedServer(t)
	moveServerName(defaultDomainName, nameEvent{name: nameAsked, to: "new.example", current: "old.example"})
	config.Set(config.ConfigFile, "BASE_DOMAIN", "new.example")
	resumeServerNames(New(&bytes.Buffer{}))
	if server.granted() != "notes sub new.example" || !server.published() {
		t.Errorf("not picked up: %s", server.granted())
	}
	if record := serverNameOf(defaultDomainName, "new.example"); record.State != nameSettled {
		t.Errorf("%+v", record)
	}
	// one that never got as far as the settings isn't
	moveServerName(defaultDomainName, nameEvent{name: nameAsked, to: "third.example", current: "new.example"})
	resumeServerNames(New(&bytes.Buffer{}))
	if domain := config.Load().BaseDomain; domain != "new.example" {
		t.Errorf("moved to %s by itself", domain)
	}
}

func TestDashboardAddressIsKeptWhenRefused(t *testing.T) {
	server := newNamedServer(t)
	if err := New(&bytes.Buffer{}).AdminCaddy(); err != nil {
		t.Fatal(err)
	}
	served, _ := os.ReadFile(config.AdminCaddy)
	server.takes(false)
	for name, change := range map[string]func(*Host) error{
		"address":   func(h *Host) error { return h.SetDashboardHost("admin.new.example") },
		"IP access": func(h *Host) error { return h.SetIPAccess(false) },
	} {
		before := config.LoadDashboard()
		if err := change(New(&bytes.Buffer{})); err == nil {
			t.Fatalf("%s: a change the web server refused was reported as done", name)
		}
		if now, _ := os.ReadFile(config.AdminCaddy); config.LoadDashboard() != before || string(now) != string(served) {
			t.Errorf("%s: nook says %+v, and the web server has\n%s", name, config.LoadDashboard(), now)
		}
	}
	if record := serverNameOf(dashboardName, "admin.old.example"); record.State != nameSettled {
		t.Errorf("%+v", record)
	}
}

// The address moves, but an app that sends people there to log in can't be published.
func TestDashboardAddressSaysWhenAnAppDidNotFollow(t *testing.T) {
	server := newNamedServer(t)
	broken := errors.New("no such account")
	works := appAccount
	calls := 0
	appAccount = func(app string) (int, int, error) {
		if calls++; calls > 1 { // it's listed, and gone when it's synced
			return 0, 0, broken
		}
		return works(app)
	}
	if err := New(&bytes.Buffer{}).SetDashboardHost("admin.new.example"); err == nil {
		t.Fatal("reported as done although an app still has the old address")
	}
	if record := serverNameOf(dashboardName, "admin.new.example"); record.State != nameStuck {
		t.Errorf("%+v", record)
	}
	appAccount = works
	resumeServerNames(New(&bytes.Buffer{}))
	if record := serverNameOf(dashboardName, "admin.new.example"); record.State != nameSettled || !server.published() {
		t.Errorf("not finished: %+v", record)
	}
}

func TestServerNameStates(t *testing.T) {
	const old, wanted, other = "old.example", "new.example", "other.example"
	moving := serverName{State: nameMoving, Name: wanted, Leaving: []string{old}}
	stuck := serverName{State: nameStuck, Name: wanted, Leaving: []string{old}, Why: "why"}
	settled := serverName{State: nameSettled, Name: wanted}
	asked := func(to, current string) nameEvent { return nameEvent{name: nameAsked, to: to, current: current} }
	for _, row := range []struct {
		before serverName
		event  nameEvent
		after  serverName
	}{
		{serverName{}, asked(wanted, old), moving},
		{serverName{}, asked(wanted, wanted), serverName{State: nameMoving, Name: wanted}},
		{settled, asked(other, wanted), serverName{State: nameMoving, Name: other, Leaving: []string{wanted}}},
		{stuck, asked(wanted, wanted), moving},
		{stuck, asked(other, wanted), serverName{State: nameMoving, Name: other, Leaving: []string{old, wanted}}},
		{moving, asked(wanted, wanted), moving},
		{moving, asked(old, wanted), serverName{State: nameMoving, Name: old, Leaving: []string{wanted}}},
		{moving, nameEvent{name: nameDone, to: wanted}, settled},
		{moving, nameEvent{name: nameFailed, to: wanted, why: "why"}, stuck},
		{moving, nameEvent{name: nameRefused, to: wanted, current: old}, serverName{State: nameSettled, Name: old}},
		{serverName{State: nameMoving, Name: other, Leaving: []string{old, wanted}}, nameEvent{name: nameRefused, to: other, current: wanted, why: "why"}, stuck},
		{moving, nameEvent{name: nameDone, to: other}, moving}, // a change this one took over from
		{settled, nameEvent{name: nameFailed, to: wanted}, settled},
		{stuck, nameEvent{name: nameDone, to: wanted}, stuck},
	} {
		after := row.before.next(row.event)
		if fmt.Sprintf("%+v", after) != fmt.Sprintf("%+v", row.after) {
			t.Errorf("%+v, %+v:\n got %+v\nwant %+v", row.before, row.event, after, row.after)
		}
	}
}

func TestWildcardHostsAreTriedAgain(t *testing.T) {
	passes, failure := 0, errors.New("the web server didn't take it")
	publish := func() error { passes++; return failure }
	now := time.Now()
	var hosts wildcardHosts
	look := func(wildcards string, after time.Duration, want int) {
		t.Helper()
		now = now.Add(after)
		if hosts = hosts.look(wildcards, now, publish); passes != want {
			t.Errorf("%d passes, want %d", passes, want)
		}
	}
	look("", 0, 0)                                    // no wildcards: nothing to do
	look("example.com=true", 0, 1)                    // fails
	look("example.com=true", wildcardLookEvery-1, 1)  // not yet
	look("example.com=true", 1, 2)                    // again, though nothing changed
	look("example.com=true", wildcardLookEvery, 2)    // waits longer each time
	look("other.example=true example.com=true", 0, 3) // but not when there's something new
	failure = nil
	look("other.example=true example.com=true", wildcardLongestRetry, 4)
	look("other.example=true example.com=true", wildcardLongestRetry, 4) // done
	look("", 0, 5)
}

func TestGrantsAreOnlyMovedFromTheDomainsBeingLeft(t *testing.T) {
	newNamedServer(t)
	os.WriteFile(config.GrantsFile, []byte("notes sub old.example\nnotes sub client.example\nnotes host old.example\n"), 0o600)
	if err := New(&bytes.Buffer{}).SetDefaultDomain("new.example"); err != nil {
		t.Fatal(err)
	}
	moved, _ := grants.Load(config.GrantsFile)
	var got []string
	for _, g := range moved {
		got = append(got, g.Kind+" "+g.Name)
	}
	slices.Sort(got)
	if strings.Join(got, ",") != "host old.example,sub client.example,sub new.example" {
		t.Error(got)
	}
}

// Open previews are at the new default domain after a change, with their settings.
func TestPreviewsMoveToTheNewDefaultDomain(t *testing.T) {
	server := newNamedServer(t)
	sites := filepath.Join(config.AppsDir, "notes", "sites")
	for _, site := range []string{"blog", "pr-1.blog.old.example", "blog-pr-2", "pr-3.client.com", "client.com", "whole.old.example", "pr-4.whole.old.example"} {
		os.MkdirAll(filepath.Join(sites, site), 0o755)
		os.WriteFile(filepath.Join(sites, site, "index.html"), []byte(site), 0o644)
	}
	for _, kind := range []string{"deploy", "site"} {
		path := Scope{kind, "pr-1.blog.old.example"}.path("notes")
		os.MkdirAll(filepath.Dir(path), 0o700)
		os.WriteFile(path, []byte("KEY="+kind+"\n"), 0o600)
	}
	server.takes(false) // the first try fails after they've moved
	if err := New(&bytes.Buffer{}).SetDefaultDomain("new.example"); err == nil {
		t.Fatal("a change that failed was reported as done")
	}
	server.takes(true)
	if err := New(&bytes.Buffer{}).SetDefaultDomain("new.example"); err != nil {
		t.Fatal(err)
	}
	want := []string{"blog", "blog-pr-2", "client.com", "pr-1.blog.new.example", "pr-3.client.com", "pr-4.whole.old.example", "whole.old.example"}
	if got := SiteNames("notes"); !slices.Equal(got, want) {
		t.Fatalf("sites: %q\nwant   %q", got, want)
	}
	if content, _ := os.ReadFile(filepath.Join(sites, "pr-1.blog.new.example", "index.html")); string(content) != "pr-1.blog.old.example" {
		t.Errorf("the preview's files: %q", content)
	}
	for _, kind := range []string{"deploy", "site"} {
		if vars, _ := EnvList("notes", Scope{kind, "pr-1.blog.new.example"}); vars == nil || !slices.Contains(vars.Keys(), "KEY") {
			t.Errorf("its %s settings stayed behind", kind)
		}
	}
	// and closing its pull request finds it
	if name, err := DeployTarget("blog", "1"); err != nil || name != "pr-1.blog.new.example" {
		t.Errorf("%s %v", name, err)
	}
}

// Cut short after the domain was saved, and then deployed again at the new address: the newer copy stays.
func TestPreviewDeployedAgainBeforeItMoved(t *testing.T) {
	newNamedServer(t)
	sites := filepath.Join(config.AppsDir, "notes", "sites")
	for _, site := range []string{"pr-1.blog.old.example", "pr-1.blog.new.example"} {
		os.MkdirAll(filepath.Join(sites, site), 0o755)
		os.WriteFile(filepath.Join(sites, site, "index.html"), []byte(site), 0o644)
	}
	before := config.AppBin
	config.AppBin = filepath.Join(t.TempDir(), "nook")
	t.Cleanup(func() { config.AppBin = before })
	os.WriteFile(config.AppBin, []byte("#!/bin/sh\ntest \"$1 $2\" = \"site rm\" && rm -r sites/\"$3\"\n"), 0o755)
	moveServerName(defaultDomainName, nameEvent{name: nameAsked, to: "new.example", current: "old.example"})
	config.Set(config.ConfigFile, "BASE_DOMAIN", "new.example")
	resumeServerNames(New(&bytes.Buffer{}))
	if got := SiteNames("notes"); !slices.Equal(got, []string{"pr-1.blog.new.example"}) {
		t.Fatalf("sites: %q", got)
	}
	if content, _ := os.ReadFile(filepath.Join(sites, "pr-1.blog.new.example", "index.html")); string(content) != "pr-1.blog.new.example" {
		t.Errorf("the older copy won: %q", content)
	}
}
