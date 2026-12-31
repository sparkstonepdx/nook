package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/config"
)

func tokensTest(t *testing.T) {
	t.Helper()
	before := config.TokensFile
	config.TokensFile = filepath.Join(t.TempDir(), "tokens")
	t.Cleanup(func() { config.TokensFile = before })
}

func TestDeployTokensKeepWhoMadeThem(t *testing.T) {
	tokensTest(t)
	for by, want := range map[string]string{
		"ada": "ada", "ann.lee": "ann.lee", "ada@admin.beta.example": "ada@admin.beta.example", "ada@203.0.113.7:8443": "ada@203.0.113.7:8443",
		MadeOnServer: MadeOnServer, "": "", "Ada Lovelace": "",
	} {
		made, err := addTokenLocked("notes", "github: sam/notes", by, "nook_"+by)
		if err != nil {
			t.Fatal(err)
		}
		for _, listed := range TokenList("notes") {
			if listed.ID == made.ID && (listed.By != want || listed.Label != "github: sam/notes" || listed != made) {
				t.Errorf("made by %q: listed as %+v", by, listed)
			}
		}
	}
	if n := len(TokenList("notes")); n != 7 {
		t.Fatalf("%d tokens, want 7", n)
	}
}

// A linked server says who's asking, and may say anything.
func TestATokensMakerCannotAddATokenOfItsOwn(t *testing.T) {
	tokensTest(t)
	forged := hashToken("nook_forged") + " shop 1 forged"
	for _, by := range []string{"ada\n" + forged + "@evil.example", "ada@evil.example\n" + forged, "ada\r" + forged, "ada\tx@evil.example"} {
		if _, err := addTokenLocked("notes", "", by, "nook_real"); err != nil {
			t.Fatal(err)
		}
	}
	if content, _ := os.ReadFile(config.TokensFile); strings.Contains(string(content), "forged") || len(TokenList("shop")) != 0 {
		t.Fatalf("a token was forged:\n%s", content)
	}
}

func TestTokensFromBeforeTheirMakerWasKept(t *testing.T) {
	tokensTest(t)
	line := hashToken("nook_old") + " notes 1700000000 github: sam/notes\n"
	os.WriteFile(config.TokensFile, []byte(line), 0o600)
	if old := TokenList("notes"); len(old) != 1 || old[0].Label != "github: sam/notes" || old[0].By != "" {
		t.Fatalf("read as %+v", old)
	}
	writeTokens(readTokens())
	if content, _ := os.ReadFile(config.TokensFile); string(content) != line {
		t.Fatalf("written back as %q", content)
	}
}
