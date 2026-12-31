package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"github.com/sparkstonepdx/nook/internal/publishing"
)

const plenty = 1 << 20

func stageNew(t *testing.T) string {
	t.Helper()
	var packed bytes.Buffer
	zipped := gzip.NewWriter(&packed)
	archive := tar.NewWriter(zipped)
	archive.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "version", Mode: 0o644, Size: 3})
	archive.Write([]byte("new"))
	archive.Close()
	zipped.Close()
	version, err := stageUpdate("blog", &packed, plenty)
	if err != nil {
		t.Fatal(err)
	}
	return version
}

func TestSwapUpdate(t *testing.T) {
	site := deployable(t)
	version := stageNew(t)
	for range 2 { // the second is after a crash that lost the first one's answer
		if code := swapUpdate("blog", version, ""); code != 0 || versionAt(site) != version {
			t.Fatalf("exit %d, %s in place, want %s", code, versionAt(site), version)
		}
	}
	next := stageNew(t)
	os.Rename(site, site+".was")
	os.Mkdir(site, 0o755)
	someoneElses := versionAt(site)
	if code := swapUpdate("blog", next, version); code != publishing.ExitReplaced || versionAt(site) != someoneElses {
		t.Fatalf("exit %d: put an update over files it wasn't meant to replace", code)
	}
	os.Rename(site, filepath.Join(filepath.Dir(site), ".old-blog")) // stopped between its two renames
	if code := swapUpdate("blog", next, someoneElses); code != 0 || versionAt(site) != next {
		t.Fatalf("exit %d, %s in place, want %s", code, versionAt(site), next)
	}
}
