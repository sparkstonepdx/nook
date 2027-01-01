package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/core"
)

func TestAddFiles(t *testing.T) {
	apps := t.TempDir()
	entry := filepath.Join(apps, "postgres.json")
	write := func(name, body string) {
		path := filepath.Join(apps, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("postgres.json", "{}")

	inline := core.CatalogApp{Files: map[string]string{"run": "inline"}}
	if err := addFiles(&inline, entry); err != nil || inline.Files["run"] != "inline" {
		t.Fatalf("an entry with no folder: %v %v", inline.Files, err)
	}

	write("postgres/run", "#!/bin/sh\nexec postgres\n")
	write("postgres/export.sh", "#!/bin/sh\n")
	var app core.CatalogApp
	if err := addFiles(&app, entry); err != nil {
		t.Fatal(err)
	}
	if len(app.Files) != 2 || app.Files["run"] != "#!/bin/sh\nexec postgres\n" || app.Files["export.sh"] != "#!/bin/sh\n" {
		t.Fatalf("read %q", app.Files)
	}
	if err := addFiles(&inline, entry); err == nil || !strings.Contains(err.Error(), "keep one") {
		t.Fatalf("a file that's in both places: %v", err)
	}
	if left := foldersWithoutApp(apps); len(left) != 0 {
		t.Fatalf("left over: %v", left)
	}

	write("postgres/lib/more.sh", "")
	if err := addFiles(&core.CatalogApp{}, entry); err == nil {
		t.Fatal("a folder inside the folder was left out without a word")
	}
	write("renamed/run", "")
	if left := foldersWithoutApp(apps); len(left) != 1 || filepath.Base(left[0]) != "renamed" {
		t.Fatalf("left over: %v", left)
	}
}
