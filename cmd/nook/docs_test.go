package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestReadDocs(t *testing.T) {
	parent := t.TempDir()
	site := filepath.Join(parent, "site")
	os.Mkdir(site, 0o755)
	os.WriteFile(filepath.Join(parent, "outside.md"), []byte("outside"), 0o644)
	os.WriteFile(filepath.Join(site, "docs.md"), []byte("# How to"), 0o644)
	for manifest, want := range map[string]string{
		`{"docs": "docs.md"}`:       "# How to",
		`{"docs": "./docs.md"}`:     "# How to",
		`{"docs": "../outside.md"}`: "",
		`{"docs": "run"}`:           "",
		`{}`:                        "",
		`not json`:                  "",
	} {
		os.WriteFile(filepath.Join(site, "nook.json"), []byte(manifest), 0o644)
		var out bytes.Buffer
		if err := readDocs(site, &out); err != nil || out.String() != want {
			t.Errorf("%s: %q %v", manifest, out.String(), err)
		}
	}
}
