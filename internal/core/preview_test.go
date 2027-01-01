package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sparkstonepdx/nook/internal/caddyfile"
	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/publishing"
)

func TestLegacyPreviewFound(t *testing.T) {
	u := &AppUser{Home: t.TempDir()}
	os.MkdirAll(filepath.Join(u.Home, "sites", "blog-pr-3"), 0o755)
	if got := u.legacyPreview("blog", "3"); got != "blog-pr-3" {
		t.Errorf("old preview there: %q", got)
	}
	if got := u.legacyPreview("blog", "4"); got != "" {
		t.Errorf("no old preview: %q", got)
	}
	if got := u.legacyPreview("client.com", "3"); got != "" {
		t.Errorf("hostname sites kept their preview name: %q", got)
	}
}

// The deploy may have stopped waiting long before this, so the sync that gets the new copy live removes the old one.
func TestLegacyPreviewStaysUntilTheNewOneIsLive(t *testing.T) {
	const legacy, preview = "blog-pr-3", "pr-3.blog.example.com"
	for kind, files := range map[string][]string{
		"static":  {"index.html", "hi"},
		"service": {"run", "#!/bin/sh\n", "nook.json", `{"kind": "service"}`},
	} {
		t.Run(kind, func(t *testing.T) {
			server := newTestServer(t)
			server.app("wren")
			u, _ := LookupApp("wren")
			server.deploy("wren", legacy, files...)
			server.mustSync("wren")

			server.set("reload-exit", "1")
			server.deploy("wren", preview, "index.html", "new")
			server.sync("wren")
			if state := server.state("wren", preview).State; state != publishing.LoadFailed || !u.hasSite(legacy) {
				t.Fatalf("the new one is %s, and the old one is there: %v", state, u.hasSite(legacy))
			}

			server.set("reload-exit", "0")
			server.deploy("wren", preview, files...)
			server.mustSync("wren")
			if state := server.state("wren", preview).State; state != publishing.Live || u.hasSite(legacy) {
				t.Fatalf("the new one is %s, and the old one is there: %v", state, u.hasSite(legacy))
			}
			if !publishingBehind("wren") {
				t.Error("nothing notices that the old one is to be taken offline")
			}
			server.mustSync("wren")
			if status := server.state("wren", legacy); status.State != "" {
				t.Errorf("the old one's record: %+v", status)
			}
			if hosts, _ := caddyfile.Hosts(appConfig("wren")); len(hosts) > 1 {
				t.Errorf("still served: %v", hosts)
			}
			if fileExists(filepath.Join(config.UnitsDir, UnitName("wren", legacy))) {
				t.Error("the old one still runs")
			}

			// a workflow that still uses the old name isn't cut off by a new one that's been live all along
			server.deploy("wren", legacy, files...)
			server.mustSync("wren")
			if !u.hasSite(legacy) {
				t.Error("removed although nothing took its place")
			}
		})
	}
}

// The web server can load a paused app's preview for another app's sake. Its files are being read by a backup then.
func TestLegacyPreviewStaysWhileItsAppIsOnHold(t *testing.T) {
	const legacy, preview = "blog-pr-3", "pr-3.blog.example.com"
	server := newTestServer(t)
	server.app("wren")
	server.app("robin")
	u, _ := LookupApp("wren")
	server.deploy("wren", legacy, "index.html", "old")
	server.mustSync("wren")
	server.set("reload-exit", "1")
	server.deploy("wren", preview, "index.html", "new")
	server.sync("wren")

	if !freezeApp("wren") {
		t.Fatal("not paused")
	}
	server.set("reload-exit", "0")
	server.deploy("robin", "docs", "index.html", "robin's")
	server.mustSync("robin")
	if state := server.state("wren", preview).State; state != publishing.Live || !u.hasSite(legacy) {
		t.Fatalf("the new one is %s, and the old one is there: %v", state, u.hasSite(legacy))
	}
}
