package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An install token is kept beside deploy tokens, reads as its label, and is never a deploy token.
func TestInstallTokens(t *testing.T) {
	old, oldExists := tokensFile, appExists
	t.Cleanup(func() { tokensFile, appExists = old, oldExists })
	tokensFile = filepath.Join(t.TempDir(), "tokens")
	appExists = func(app string) bool { return app == "registry" || app == "blog" }

	dep, _, err := TokenCreate("blog", "ci")
	if err != nil {
		t.Fatal(err)
	}
	rd, info, err := TokenCreateRead("registry", "laptop")
	if err != nil || !info.Read || info.App != "registry" {
		t.Fatalf("%+v %v", info, err)
	}
	unlabeled, info2, _ := TokenCreateRead("registry", "")
	if _, _, err := TokenCreateRead("gone", ""); err == nil {
		t.Error("made a token for an app that isn't there")
	}
	b, _ := os.ReadFile(tokensFile)
	if !strings.Contains(string(b), " read:registry ") || strings.Count(string(b), "\n") != 3 {
		t.Fatalf("file:\n%s", b)
	}
	if app, ok := TokenApp(dep); !ok || app != "blog" {
		t.Errorf("deploy token: %q %v", app, ok)
	}
	if _, ok := TokenApp(rd); ok {
		t.Error("an install token deploys")
	}
	if _, _, ok := TokenReader(dep); ok {
		t.Error("a deploy token reads as an install token")
	}
	if app, who, ok := TokenReader(rd); !ok || app != "registry" || who != "laptop" {
		t.Errorf("install token: %q %q %v", app, who, ok)
	}
	if _, who, _ := TokenReader(unlabeled); who != info2.ID {
		t.Errorf("unlabeled reads as %q, not its id", who)
	}
	if l := TokenList("registry"); len(l) != 2 || !l[0].Read {
		t.Errorf("list %+v", l)
	}
	if err := TokenRevoke("registry", info.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := TokenReader(rd); ok {
		t.Error("revoked token still reads")
	}
	tokensDropApp("registry")
	if l := TokenList(""); len(l) != 1 || l[0].App != "blog" {
		t.Errorf("after dropping the app: %+v", l)
	}
}
