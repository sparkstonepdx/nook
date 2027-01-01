package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/caddyfile"
	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/configtest"
	"github.com/sparkstonepdx/nook/internal/publishing"
)

const app = "wren"

// deployable is an app's home with a build ready to deploy as blog.
func deployable(t *testing.T) (site string) {
	configtest.Under(t)
	home := filepath.Join(config.AppsDir, app)
	t.Setenv("HOME", home)
	for _, folder := range []string{filepath.Join(home, "sites"), filepath.Join(home, "builds", "blog"), config.PublishDir, config.CaddyAppsDir} {
		os.MkdirAll(folder, 0o755)
	}
	wait := deployWait
	t.Cleanup(func() { deployWait = wait })
	return filepath.Join(home, "sites", "blog")
}

// publishAs stands in for sync: it writes the Caddy file at once, and how far the site is as state.
func publishAs(t *testing.T, site string, state publishing.State) {
	for {
		if _, err := os.Stat(site); err == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	version, err := publishing.FolderVersion(publishing.CurrentFolder, site)
	if err != nil {
		t.Error(err)
	}
	text := caddyfile.Render("", []caddyfile.Site{{Host: "blog.example.com", Folder: "blog", Version: version}}, nil, nil)
	os.WriteFile(filepath.Join(config.CaddyAppsDir, app+".caddy"), []byte(text), 0o644)
	record := publishing.Record{Sites: map[string]publishing.Status{"blog": {State: state, Version: version, Why: "why"}}}
	if err := publishing.Write(app, os.Getgid(), record); err != nil {
		t.Error(err)
	}
}

func TestDeployExitCodes(t *testing.T) {
	for state, want := range map[publishing.State]int{publishing.Live: 0, publishing.Refused: 2, publishing.Loading: 3, publishing.Failed: 4, publishing.LoadFailed: 4} {
		site := deployable(t)
		if state.Answer() == publishing.AnswerWaiting {
			deployWait = 200 * time.Millisecond
		}
		published := make(chan struct{})
		go func() { publishAs(t, site, state); close(published) }()
		if code := deploySite(t); code != want {
			t.Errorf("%s: exit %d, want %d", state, code, want)
		}
		<-published
	}
}

func deploySite(t *testing.T) int {
	t.Helper()
	return site([]string{"deploy", "--move", filepath.Join(home(), "builds", "blog"), "blog"})
}

func TestDeployNobodyGotTo(t *testing.T) {
	deployable(t)
	deployWait = 50 * time.Millisecond
	if code := deploySite(t); code != publishing.AnswerWaiting.ExitCode() {
		t.Fatalf("exit %d", code)
	}
}
