package core

import (
	"os"
	"path/filepath"
	"testing"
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
