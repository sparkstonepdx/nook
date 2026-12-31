package core

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestDocsFill(t *testing.T) {
	settings := map[string]string{"RUNNER_LABELS": "nook"}
	values := docsValues{
		app: "ci", site: "runners",
		hosts:   map[string]string{"runners": "runners.example.com", "api": "api.example.com"},
		setting: func(key string) (string, bool) { value, ok := settings[key]; return value, ok },
	}
	for text, want := range map[string]string{
		"{{app}} is at {{url}}":                    "ci is at https://runners.example.com",
		"{{ host }} and {{url:api}}":               "runners.example.com and https://api.example.com",
		"{{url:gone}}":                             "(no address yet)",
		"[self-hosted, {{setting:RUNNER_LABELS}}]": "[self-hosted, nook]",
		"{{setting:TOOLS}}":                        "(not set)",
		"${{ secrets.NOOK_TOKEN }}":                "${{ secrets.NOOK_TOKEN }}", // a workflow's own, left alone
	} {
		if got := values.fill(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

func TestCatalogDocs(t *testing.T) {
	entry := CatalogApp{ID: "thing", Env: []EnvField{{Key: "LABELS"}, {Key: "TOKEN", Secret: true}}}
	for docs, allowed := range map[string]bool{
		"{{url}} {{setting:LABELS}}":        true,
		"{{setting:TOKEN}}":                 false,
		"{{ setting:TOKEN }}":               false,
		"{{setting:OTHER}}":                 false,
		strings.Repeat("a", MaxDocsBytes+1): false,
	} {
		entry.Docs = docs
		if err := entry.checkDocs(); (err == nil) != allowed {
			t.Errorf("%.40q: %v", docs, err)
		}
	}
	entry.Docs, entry.Files = "x", map[string]string{storeDocsFile: "y"}
	if entry.checkDocs() == nil {
		t.Error("docs that would replace one of the entry's own files were accepted")
	}
}

// A store app's docs reach its site folder, and its nook.json names them.
func TestSitePackageHasDocs(t *testing.T) {
	pkg, err := packageBytes(t, CatalogApp{ID: "thing", Name: "Thing", Version: "v1", Binary: "thing", Docs: "# Thing"}, []byte("ELF"))
	if err != nil {
		t.Fatal(err)
	}
	unzipped, err := gzip.NewReader(bytes.NewReader(pkg))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for archive := tar.NewReader(unzipped); ; {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		files[header.Name], _ = io.ReadAll(archive)
	}
	var manifest Manifest
	if err := json.Unmarshal(files["nook.json"], &manifest); err != nil || manifest.Docs != storeDocsFile || string(files[storeDocsFile]) != "# Thing" {
		t.Fatalf("nook.json %s, docs %q: %v", files["nook.json"], files[storeDocsFile], err)
	}
}
