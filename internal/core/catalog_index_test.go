package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/update"
)

func runningNook(t *testing.T, version string) {
	t.Helper()
	old := update.Version
	t.Cleanup(func() { update.Version = old })
	update.Version = version
}

func sampleEntry(id string) CatalogApp {
	return CatalogApp{
		ID: id, Name: strings.ToUpper(id), Description: "An app", Version: "v1.2.0", Binary: id,
		Artifacts: map[string]Artifact{"amd64": {URL: "https://example.com/" + id, SHA256: strings.Repeat("a", 64), Format: "raw"}},
	}
}

func encoded(t *testing.T, apps ...CatalogApp) []byte {
	t.Helper()
	data, err := EncodeCatalog(Catalog{Generated: "now", Apps: apps})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func decoded(t *testing.T, data []byte) map[string]CatalogApp {
	t.Helper()
	c, err := decodeCatalog(CatalogSource{ID: OfficialCatalog, Name: "Official"}, data)
	if err != nil {
		t.Fatal(err)
	}
	apps := map[string]CatalogApp{}
	for _, a := range c.Apps {
		apps[a.ID] = a
	}
	return apps
}

func TestCatalogEntryNeedsNewerNook(t *testing.T) {
	stun := sampleEntry("stun")
	stun.Nook, stun.Ports, stun.Experimental = "1.64.0", []PublicPort{stunPort}, true
	data := encoded(t, sampleEntry("notes"), stun)

	runningNook(t, "v1.63.0")
	old := decoded(t, data)
	if got := old["stun"]; !got.NeedsNewerNook || got.Nook != "1.64.0" || got.Binary != "" || got.Description != "An app" || !got.Experimental {
		t.Fatalf("an older nook gets the listing: %+v", got)
	}
	if got := old["notes"]; got.NeedsNewerNook || got.Binary != "notes" {
		t.Fatalf("other apps are as they were: %+v", got)
	}
	if err := old["stun"].newerNookError(); err.Error() != "STUN needs nook 1.64.0 or newer, and this server runs v1.63.0: update nook first" {
		t.Error(err)
	}

	for _, version := range []string{"v1.64.0", "v1.70.2", "v2.0.0", "dev"} {
		update.Version = version
		got := decoded(t, data)["stun"]
		want := stun
		want.Catalog, want.CatalogName, want.Official = OfficialCatalog, "Official", true
		if !reflect.DeepEqual(got, want) {
			t.Errorf("nook %s gets the whole entry:\n%+v\n%+v", version, got, want)
		}
	}
}

func TestUnreadableCatalogEntry(t *testing.T) {
	runningNook(t, "v1.64.0")
	var index map[string]any
	json.Unmarshal(encoded(t, sampleEntry("notes"), sampleEntry("later")), &index)
	apps := index["apps"].([]any)
	apps[1].(map[string]any)["ports"] = []any{map[string]any{"range": "9000-9100"}}

	data, _ := json.Marshal(index)
	if got := decoded(t, data); len(got) != 1 || got["notes"].ID != "notes" {
		t.Fatalf("only the unreadable entry is left out: %v", got)
	}

	// the same entry, saying it needs a newer nook, is listed
	apps[1] = map[string]any{"id": "later", "name": "Later", "version": "v2.0.0", "nook": "9.0.0", "full": apps[1]}
	data, _ = json.Marshal(index)
	if got := decoded(t, data); len(got) != 2 || !got["later"].NeedsNewerNook {
		t.Fatalf("listed without reading the rest of it: %v", got)
	}
}

// Nooks before 1.64 check every entry the same way and skip the ones that fail.
func TestListingIsSkippedByOlderNooks(t *testing.T) {
	stun := sampleEntry("stun")
	stun.Nook, stun.Ports = "1.64.0", []PublicPort{stunPort}
	var older struct {
		Apps []struct {
			ID     string `json:"id"`
			Binary string `json:"binary"`
			Ports  []int  `json:"ports"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(encoded(t, stun), &older); err != nil {
		t.Fatalf("an older nook can't read the catalog: %v", err)
	}
	if fileNameRE.MatchString(older.Apps[0].Binary) {
		t.Fatal("a listing has no binary, so an older nook never installs it")
	}
}

func TestCatalogEntryNookVersion(t *testing.T) {
	for _, bad := range []string{"1.64", "v1.64.0", "latest", ">=1.64.0"} {
		a := sampleEntry("notes")
		a.Nook = bad
		if a.check() == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
