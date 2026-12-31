package core

// The cells of the publishing table that were bugs: what a sync does, and what everyone is told, when a step fails,
// stops half way or takes its time.

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/publishing"
	"github.com/sparkstonepdx/nook/internal/rpc"
)

const reload = "reload caddy"

func TestFailedReloadIsTriedAgain(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "blog", "index.html", "one")
	server.set("reload-exit", "1")
	out, err := server.sync("wren")
	if err == nil {
		t.Errorf("a sync whose reload failed said it worked:\n%s", out)
	}
	if strings.Contains(out, "live https://blog.example.com") {
		t.Errorf("said it's live when the web server didn't load it:\n%s", out)
	}
	if server.site("wren", "blog").Live {
		t.Error("the dashboard says it's live when the web server didn't load it")
	}
	server.set("reload-exit", "0")
	out = server.mustSync("wren")
	if n := server.calls(reload); n != 2 {
		t.Errorf("%d reloads: the one that failed was never tried again", n)
	}
	if !strings.Contains(out, "live https://blog.example.com") || !server.site("wren", "blog").Live {
		t.Errorf("not live after the reload that worked:\n%s", out)
	}
}

func TestReloadOnlyWhenNeeded(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "blog", "index.html", "one")
	server.mustSync("wren")
	server.deploy("wren", "blog", "index.html", "two") // same config
	server.mustSync("wren")
	server.mustSync("wren")
	if n := server.calls(reload); n != 1 {
		t.Fatalf("%d reloads for one change to the config", n)
	}
	if err := New(io.Discard).SyncAll(); err != nil || server.calls(reload) != 1 {
		t.Fatalf("%v, %d reloads", err, server.calls(reload))
	}
}

// A sync that dies between writing the config and loading it leaves the right file on disk.
func TestReloadAfterAnUnfinishedSync(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.app("robin")
	server.deploy("robin", "news", "index.html", "one")
	server.mustSync("robin")
	server.deploy("wren", "blog", "index.html", "one")
	server.mustSync("wren")
	written, _ := os.ReadFile(filepath.Join(config.CaddyAppsDir, "wren.caddy"))
	os.RemoveAll(filepath.Join(config.AppsDir, "wren", "sites", "blog"))
	server.mustSync("wren")
	server.deploy("wren", "blog", "index.html", "one")
	os.WriteFile(filepath.Join(config.CaddyAppsDir, "wren.caddy"), written, 0o644)
	before := server.calls(reload)
	server.mustSync("wren")
	if n := server.calls(reload) - before; n != 1 {
		t.Fatalf("%d reloads after a sync that stopped before its own", n)
	}
}

func TestManyAppsOneReload(t *testing.T) {
	server := newTestServer(t)
	for _, app := range []string{"wren", "robin", "finch"} {
		server.app(app)
		server.deploy(app, app+"-site", "index.html", "one")
	}
	server.set("reload-exit", "1")
	if err := New(io.Discard).SyncAll(); err == nil {
		t.Error("said it worked")
	}
	if n := server.calls(reload); n != 1 {
		t.Fatalf("%d tries at a web server that isn't answering: each one holds everything up", n)
	}
}

func TestAddressGoesToWhoeverWasRefusedIt(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.app("robin")
	server.deploy("wren", "blog", "index.html", "wren's")
	server.mustSync("wren")
	server.deploy("robin", "blog", "index.html", "robin's")
	server.mustSync("robin")
	if info := server.site("robin", "blog"); info.Live || info.Refused == "" {
		t.Fatalf("two apps, one address: %+v", info)
	}
	os.RemoveAll(filepath.Join(config.AppsDir, "wren", "sites", "blog"))
	server.mustSync("wren")
	if info := server.site("robin", "blog"); !info.Live {
		t.Fatalf("the address is free, and nothing published it: %+v", info)
	}
}

func TestTheDashboardsOldAddressGoesToWhoeverWasRefusedIt(t *testing.T) {
	for name, move := range map[string]func(*Host) error{
		"changed": func(h *Host) error { return h.SetDashboardHost("new.example.com") },
		"finished after a restart": func(h *Host) error {
			if _, err := startDashboardHost("new.example.com"); err != nil {
				return err
			}
			resumeServerNames(h)
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := newTestServer(t)
			server.write(config.DashboardEnv, "DASHBOARD_HOST=blog.example.com\n")
			server.app("wren")
			server.deploy("wren", "blog", "index.html", "hi")
			server.mustSync("wren")
			if state := server.state("wren", "blog").State; state != publishing.Refused {
				t.Fatalf("%s at the dashboard's address", state)
			}
			if err := move(New(io.Discard)); err != nil {
				t.Fatal(err)
			}
			if state := server.state("wren", "blog").State; state != publishing.Live {
				t.Errorf("%s: the address is free, and nothing published it", state)
			}
		})
	}
}

func TestUpdatingNookDoesNotRestartApps(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "api", "run", "#!/bin/sh\n")
	server.mustSync("wren")
	restart := "restart " + UnitName("wren", "api")
	if server.calls(restart) != 1 {
		t.Fatalf("%d starts", server.calls(restart))
	}
	folder, _ := os.Stat(filepath.Join(config.AppsDir, "wren", "sites", "api"))
	recorded := filepath.Join(config.StateDir, "wren--api.id")
	server.write(recorded, strconv.FormatUint(folder.Sys().(*syscall.Stat_t).Ino, 10)) // what an older nook wrote
	server.mustSync("wren")
	if server.calls(restart) != 1 {
		t.Fatal("restarted an app whose files didn't change")
	}
}

// ext4 hands a deleted folder's inode to the next new one, so two deploys while a sync runs can end on the inode
// that's live already.
func TestReusedInodeIsANewDeploy(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "api", "run", "#!/bin/sh\necho one\n")
	server.mustSync("wren")
	folder := filepath.Join(config.AppsDir, "wren", "sites", "api")
	first, _ := os.Stat(folder)
	os.RemoveAll(folder)
	os.Mkdir(folder, 0o755)
	again, _ := os.Stat(folder)
	if version, _ := publishing.FolderVersion(publishing.CurrentFolder, folder); !os.SameFile(first, again) || !strings.Contains(version, "-") {
		t.Skip("this filesystem gave the new folder another inode, or has no inode generations")
	}
	os.WriteFile(filepath.Join(folder, "run"), []byte("#!/bin/sh\necho two\n"), 0o755)
	server.mustSync("wren")
	if n := server.calls("restart " + UnitName("wren", "api")); n != 2 {
		t.Fatalf("%d starts: the new files aren't running", n)
	}
}

func (s *testServer) state(app, site string) publishing.Status {
	record, _ := publishing.Read(app)
	return record.Sites[site]
}

// G14: a deploy waits for this record, so it can't say live before the web server has loaded it.
func TestNotLiveUntilLoaded(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "blog", "index.html", "one")
	reloading, goOn := filepath.Join(server.dir, "reloading"), filepath.Join(server.dir, "go-on")
	syscall.Mkfifo(reloading, 0o600)
	syscall.Mkfifo(goOn, 0o600)
	done := make(chan error)
	go func() { _, err := server.sync("wren"); done <- err }()
	os.ReadFile(reloading) // returns once the reload is running
	if status := server.state("wren", "blog"); status.State != publishing.Loading {
		t.Errorf("while the web server loads it: %+v", status)
	}
	os.WriteFile(goOn, nil, 0o600)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if status := server.state("wren", "blog"); status.State != publishing.Live {
		t.Fatalf("%+v", status)
	}
}

func TestRejectedConfigIsAFailure(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "blog", "index.html", "one")
	server.mustSync("wren")
	server.deploy("wren", "news", "index.html", "one")
	server.set("validate-exit", "1")
	if _, err := server.sync("wren"); err == nil {
		t.Error("said it worked")
	}
	if status := server.state("wren", "news"); status.State != publishing.Failed || status.Why == "" {
		t.Errorf("%+v", status)
	}
	if status := server.state("wren", "blog"); status.State != publishing.Live || !server.site("wren", "blog").Live {
		t.Errorf("the site that was live still is: %+v", status)
	}
	if info := server.site("wren", "news"); info.Live || info.Failed == "" {
		t.Errorf("the dashboard should say it failed: %+v", info)
	}
	server.set("validate-exit", "0")
	server.mustSync("wren")
	if status := server.state("wren", "news"); status.State != publishing.Live {
		t.Errorf("%+v", status)
	}
}

func TestOtherAppsLoadPublishesTheOneThatFailed(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.app("robin")
	server.deploy("wren", "blog", "index.html", "one")
	server.set("reload-exit", "1")
	server.sync("wren")
	if status := server.state("wren", "blog"); status.State != publishing.LoadFailed {
		t.Fatalf("%+v", status)
	}
	server.set("reload-exit", "0")
	server.deploy("robin", "news", "index.html", "one")
	server.mustSync("robin")
	if status := server.state("wren", "blog"); status.State != publishing.Live {
		t.Fatalf("robin's reload loaded wren's config too: %+v", status)
	}
}

// A new version of an app whose config Caddy already has is live, whatever is wrong with the rest of the config.
func TestFailedLoadLeavesUnchangedAppsLive(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.app("robin")
	server.deploy("wren", "blog", "index.html", "one")
	server.mustSync("wren")
	server.set("reload-exit", "1")
	server.deploy("robin", "news", "index.html", "one")
	server.sync("robin")
	server.deploy("wren", "blog", "index.html", "two")
	server.sync("wren")
	if status := server.state("wren", "blog"); status.State != publishing.Live {
		t.Fatalf("%+v", status)
	}
}

func TestCaddyRestart(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "blog", "index.html", "one")
	server.set("reload-exit", "1")
	server.sync("wren")
	server.set("run", "second-run") // it read the files as it started
	server.set("reload-exit", "0")
	if !server.site("wren", "blog").Live {
		t.Error("the web server loaded it when it started")
	}
	before := server.calls(reload)
	server.mustSync("wren")
	server.mustSync("wren")
	if n := server.calls(reload) - before; n != 1 {
		t.Errorf("%d reloads: what a new run has loaded isn't known until nook has loaded it once", n)
	}
	if status := server.state("wren", "blog"); status.State != publishing.Live {
		t.Errorf("%+v", status)
	}
	if err := New(io.Discard).restartCaddyNow(); err != nil {
		t.Fatal(err)
	}
	before = server.calls(reload)
	server.mustSync("wren")
	if server.calls(reload) != before {
		t.Error("reloaded right after nook's own restart, which loaded everything")
	}
}

func TestSitesWithoutAnAddress(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	server.deploy("wren", "queue", "run", "#!/bin/sh\n", "nook.json", `{"kind": "service"}`)
	server.deploy("wren", "php", "nook.json", `{"kind": "runtime", "provides": {"php": {"version": "8"}}}`)
	server.deploy("wren", "broken", "run", "#!/bin/sh\n", "nook.json", `{"kind": "nonsense"}`)
	server.sync("wren")
	for site, want := range map[string]publishing.State{"queue": publishing.Live, "php": publishing.Live, "broken": publishing.Failed} {
		if status := server.state("wren", site); status.State != want {
			t.Errorf("%s: %+v, want %s", site, status, want)
		}
	}
}

func TestDeployAnswers(t *testing.T) {
	server := newTestServer(t)
	server.app("wren")
	token, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := addTokenLocked("wren", "test", MadeOnServer, token); err != nil {
		t.Fatal(err)
	}
	upload, _ := os.Open(os.DevNull)
	defer upload.Close()
	for _, answer := range []publishing.Answer{publishing.AnswerLive, publishing.AnswerWaiting, publishing.AnswerRefused, publishing.AnswerFailed} {
		server.write(config.AppBin, "#!/bin/sh\n[ \"$1\" = internal-unpack ] && exit 0\necho 'deployed blog (static)'\nexit "+strconv.Itoa(answer.ExitCode())+"\n")
		os.Chmod(config.AppBin, 0o755)
		response := DispatchDeploy(&rpc.Request{Secret: token, Params: map[string]string{"site": "blog"}}, upload)
		var result DeployResult
		json.Unmarshal(response.Data, &result)
		if result.State != answer || result.Live != (answer == publishing.AnswerLive) || (result.Problem == "") != result.Live {
			t.Errorf("%s: %+v %s", answer, result, response.Error)
		}
		if wantStatus := map[bool]int{true: 0, false: 409}[result.Live]; response.Status != wantStatus {
			t.Errorf("%s: HTTP %d: an older action reads 409 as not live", answer, response.Status)
		}
	}
	stopWatching("wren")
	if why := notLiveReason("wren", "blog", publishing.AnswerWaiting); !strings.Contains(why, "being moved or restored") {
		t.Errorf("nothing goes live by itself while it isn't watched: %s", why)
	}
}
