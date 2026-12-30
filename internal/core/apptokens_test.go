package core

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var testAdmin = tokenUser{name: "ada"}

func setUpAppTokens(t *testing.T) {
	t.Helper()
	tokensFile, usedFile, specsDir, lock := appTokensFile, appTokensUsedFile, tokenSpecsDir, lockFile
	t.Cleanup(func() {
		appTokensFile, appTokensUsedFile, tokenSpecsDir, lockFile = tokensFile, usedFile, specsDir, lock
	})
	directory := t.TempDir()
	appTokensFile, appTokensUsedFile, tokenSpecsDir = filepath.Join(directory, "tokens.json"), filepath.Join(directory, "used.json"), directory
	lockFile = filepath.Join(directory, "lock")
	recordTokenSpecs("files", map[string]TokenSpec{"files": {For: []string{"app", "name"}, Scopes: map[string]string{"read": "List", "write": "Upload"}}})
	recordTokenSpecs("reports", map[string]TokenSpec{"reports": {For: []string{"app", "all"}, Scopes: map[string]string{"read": "Read"}}})
}

func filesRequest(target string, scopes ...string) AppTokenRequest {
	return AppTokenRequest{App: "files", Site: "files", Label: "laptop", For: target, Scopes: scopes}
}

func TestTokenSpecCheck(t *testing.T) {
	read := map[string]string{"read": "Read"}
	for name, spec := range map[string]TokenSpec{
		"no for":         {Scopes: read},
		"unknown for":    {For: []string{"folder"}, Scopes: read},
		"twice":          {For: []string{"all", "all"}, Scopes: read},
		"no scopes":      {For: []string{"all"}},
		"bad scope":      {For: []string{"all"}, Scopes: map[string]string{"Read all": "Read"}},
		"no description": {For: []string{"all"}, Scopes: map[string]string{"read": " "}},
	} {
		if spec.check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := (TokenSpec{For: []string{"app", "name", "all"}, Scopes: read}).check(); err != nil {
		t.Error(err)
	}
}

func TestAppTokenChecksOnlyOnItsSite(t *testing.T) {
	setUpAppTokens(t)
	secret, made, err := appTokenCreate(testAdmin, filesRequest("name:design-assets", "write", "read", "read"))
	if err != nil {
		t.Fatal(err)
	}
	found, err := checkAppToken("files", "files", secret)
	if err != nil || found.For != "name:design-assets" || !slices.Equal(found.Scopes, []string{"read", "write"}) {
		t.Fatalf("%+v %v", found, err)
	}
	if _, err := checkAppToken("reports", "reports", secret); err != errUnknownAppToken {
		t.Errorf("another app's site took it: %v", err)
	}
	if content, _ := os.ReadFile(appTokensFile); strings.Contains(string(content), secret) {
		t.Error("the token itself is on disk")
	}
	if readAppTokensUsed()[made.ID] != time.Now().Truncate(appTokenUsedPrecision).Unix() {
		t.Error("its use wasn't noted")
	}
	if _, err := appTokenRevoke(testAdmin, made.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := checkAppToken("files", "files", secret); err != errUnknownAppToken {
		t.Errorf("still works once revoked: %v", err)
	}
}

func TestAppTokenOnlyWhatTheAppOffers(t *testing.T) {
	setUpAppTokens(t)
	for name, wanted := range map[string]AppTokenRequest{
		"all, where it isn't offered":   filesRequest("all", "read"),
		"a scope it doesn't have":       filesRequest("name:x", "delete"),
		"no scope":                      filesRequest("name:x"),
		"a name with a slash":           filesRequest("name:../x", "read"),
		"an app that isn't here":        filesRequest("app:nosuchapp", "read"),
		"all with something after it":   {App: "reports", Site: "reports", Label: "x", For: "all:x", Scopes: []string{"read"}},
		"a name, where it's app or all": {App: "reports", Site: "reports", Label: "x", For: "name:x", Scopes: []string{"read"}},
		"a site that takes none":        {App: "files", Site: "blog", Label: "x", For: "name:x", Scopes: []string{"read"}},
		"no label":                      {App: "files", Site: "files", For: "name:x", Scopes: []string{"read"}},
	} {
		if _, _, err := appTokenCreate(testAdmin, wanted); err == nil {
			t.Errorf("%s: made", name)
		}
	}
	if store, _ := readAppTokens(); len(store.Tokens)+len(store.Names) != 0 {
		t.Errorf("a refused token left something: %+v", store)
	}
}

func TestMembersOnlyTheirApps(t *testing.T) {
	setUpAppTokens(t)
	member := tokenUser{name: "mo", member: true, apps: []string{"files"}}
	if _, _, err := appTokenCreate(member, filesRequest("name:design-assets", "read")); err == nil {
		t.Error("a member reserved a name")
	}
	_, made, err := appTokenCreate(testAdmin, filesRequest("name:design-assets", "read"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := appTokenCreate(member, filesRequest("name:design-assets", "read")); err != nil {
		t.Errorf("a name that's there already: %v", err)
	}
	stranger := tokenUser{name: "sam", member: true}
	if _, _, err := appTokenCreate(stranger, filesRequest("name:design-assets", "read")); err == nil {
		t.Error("made a token for an app they weren't given")
	}
	if _, err := appTokenRevoke(stranger, made.ID); err == nil {
		t.Error("revoked a token of an app they weren't given")
	}
	if view, _ := appTokensView(stranger); len(view.Tokens)+len(view.Issuers)+len(view.Apps)+len(view.Names) != 0 {
		t.Errorf("a stranger sees %+v", view)
	}
}

func TestReservedNameKeepsAppsOut(t *testing.T) {
	setUpAppTokens(t)
	_, made, err := appTokenCreate(testAdmin, filesRequest("name:trellis", "read"))
	if err != nil {
		t.Fatal(err)
	}
	if checkNameFree("trellis") == nil {
		t.Error("an app could take the name")
	}
	if checkNameFree("almanac") != nil {
		t.Error("a free name was refused")
	}
	if releaseName("trellis") == nil {
		t.Error("released while a token is for it")
	}
	appTokenRevoke(testAdmin, made.ID)
	if err := releaseName("trellis"); err != nil {
		t.Fatal(err)
	}
	if err := checkNameFree("trellis"); err != nil {
		t.Error(err)
	}
}

func TestDeletedAppTakesItsTokens(t *testing.T) {
	setUpAppTokens(t)
	writeAppTokens(appTokenStore{Tokens: []storedAppToken{
		{"a", AppToken{ID: "a", App: "files", For: "app:almanac"}},
		{"b", AppToken{ID: "b", App: "almanac", For: "all"}},
		{"c", AppToken{ID: "c", App: "files", For: "name:almanac"}},
	}})
	if err := appTokensDropApp("almanac"); err != nil {
		t.Fatal(err)
	}
	if store, _ := readAppTokens(); len(store.Tokens) != 1 || store.Tokens[0].ID != "c" {
		t.Errorf("%+v", store.Tokens)
	}
}

// A file that can't be read isn't an empty one: writing over it would drop every token.
func TestUnreadableTokensAreKept(t *testing.T) {
	setUpAppTokens(t)
	os.WriteFile(appTokensFile, []byte("{broken"), 0o600)
	if _, _, err := appTokenCreate(testAdmin, filesRequest("name:x", "read")); err == nil {
		t.Error("made a token over a broken file")
	}
	if content, _ := os.ReadFile(appTokensFile); string(content) != "{broken" {
		t.Errorf("the file was replaced: %s", content)
	}
	if checkNameFree("x") == nil {
		t.Error("an app could be created without knowing the reserved names")
	}
}

func TestManagersCantMakeAppTokens(t *testing.T) {
	manager := Link{Name: "studio", Kind: LinkManager, Role: RoleAdmin}
	if LinkAllowed(manager, "appTokenCreate") == nil {
		t.Error("a manager could open an app's data")
	}
	if err := LinkAllowed(manager, "appTokenRevoke"); err != nil {
		t.Error(err)
	}
	if LinkAllowed(Link{Kind: LinkSame}, "appTokenCheck") == nil {
		t.Error("a linked server could try tokens here")
	}
}

func TestMembersSeeOnlyTheirAppsTokens(t *testing.T) {
	setUpAppTokens(t)
	member := tokenUser{name: "mo", member: true, apps: []string{"files", "almanac"}}
	writeAppTokens(appTokenStore{Tokens: []storedAppToken{
		{"a", AppToken{ID: "theirs", App: "files", For: "app:almanac"}},
		{"b", AppToken{ID: "hidden", App: "files", For: "app:trellis"}},
	}})
	view, err := appTokensView(member)
	if err != nil || len(view.Tokens) != 1 || view.Tokens[0].ID != "theirs" {
		t.Errorf("%+v %v", view.Tokens, err)
	}
	if slices.Contains(view.Apps, "trellis") {
		t.Error("sees an app they weren't given")
	}
	if _, err := appTokenRevoke(member, "hidden"); err == nil {
		t.Error("revoked a token they can't see")
	}
	if _, _, err := appTokenCreate(member, filesRequest("app:trellis", "read")); err == nil || !strings.Contains(err.Error(), "your login can't use") {
		t.Errorf("a token for an app they weren't given: %v", err)
	}
}
