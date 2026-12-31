package core

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pgEntry() CatalogApp {
	return CatalogApp{ID: "postgres", Name: "PostgreSQL", Version: "17", Kind: "service", Versions: []string{"16", "17"},
		Apt:      &AptSource{Packages: []string{"postgresql-{version}"}, Repo: "pgdg"},
		Mask:     []string{"postgresql@{version}-main"},
		Provides: map[string]ProvideSpec{"postgres": {Env: map[string]string{"DATABASE_URL": ""}, Provision: "./provision.sh"}},
		Files:    map[string]string{"run": "#!/bin/sh\nexec /usr/lib/postgresql/{version}/bin/postgres\n", "provision.sh": "#!/bin/sh\n"}}
}

func TestAptEntry(t *testing.T) {
	a := pgEntry()
	if err := a.check(); err != nil {
		t.Fatal(err)
	}
	v := a.withVersion("16")
	if v.Apt.Packages[0] != "postgresql-16" || v.Mask[0] != "postgresql@16-main" || !strings.Contains(v.Files["run"], "/postgresql/16/") || v.Provides["postgres"].Version != "16" {
		t.Fatalf("withVersion: %+v %v %q %+v", v.Apt, v.Mask, v.Files["run"], v.Provides)
	}
	if a.Apt.Packages[0] != "postgresql-{version}" {
		t.Fatal("withVersion changed the entry it was given")
	}
	for _, bad := range []func(*CatalogApp){
		func(a *CatalogApp) { a.Apt.Packages = []string{"postgresql; rm -rf /"} },
		func(a *CatalogApp) { a.Binary = "postgres" },
		func(a *CatalogApp) { a.Versions = []string{"17-beta"} },
		func(a *CatalogApp) { a.Mask = []string{"x y"} },
		func(a *CatalogApp) { delete(a.Files, "run") },
	} {
		b := pgEntry()
		bad(&b)
		if b.check() == nil {
			t.Errorf("accepted %+v", b)
		}
	}
	for _, r := range []AptRepo{
		{URL: "http://apt.example", Suite: "x", Components: []string{"main"}, Key: strings.Repeat("A", 40), KeyURL: "https://k"},
		{URL: "https://apt.example", Suite: "x", Components: []string{"main"}, Key: "ACCC4CF8", KeyURL: "https://k"},
		{URL: "https://apt.example\nURIs: https://evil", Suite: "x", Components: []string{"main"}, Key: strings.Repeat("A", 40), KeyURL: "https://k"},
	} {
		if r.check() == nil {
			t.Errorf("accepted repo %+v", r)
		}
	}
}

func TestAptPackage(t *testing.T) {
	before := storeScratch
	storeScratch = t.TempDir()
	t.Cleanup(func() { storeScratch = before })
	a := pgEntry().withVersion("17")
	pkg, done, err := aptPackage(a)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	b, _ := os.ReadFile(pkg)
	zr, _ := gzip.NewReader(bytes.NewReader(b))
	tr := tar.NewReader(zr)
	got := map[string]int64{}
	var man string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		body, _ := io.ReadAll(tr)
		got[h.Name] = h.Mode
		if h.Name == "nook.json" {
			man = string(body)
		}
	}
	if len(got) != 3 || got["run"] != 0o755 || got["provision.sh"] != 0o755 || got["nook.json"] != 0o644 {
		t.Fatalf("package: %v", got)
	}
	if !strings.Contains(man, `"provides"`) || !strings.Contains(man, `"provision": "./provision.sh"`) || !strings.Contains(man, `"version": "17"`) {
		t.Fatalf("nook.json: %s", man)
	}
}

func TestAptInstallSteps(t *testing.T) {
	var calls []string
	old, oldSrc, oldKey, oldFetch := aptRun, aptSourceDir, aptKeyDir, aptFetchKey
	aptFetchKey = func(string) ([]byte, error) { return []byte("KEY"), nil }
	dir := t.TempDir()
	aptSourceDir, aptKeyDir = filepath.Join(dir, "sources"), filepath.Join(dir, "keys")
	fpr := strings.Repeat("B", 40)
	aptRun = func(env []string, name string, args ...string) (string, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name == "gpg" {
			return "pub:-:4096:1:7FCC7D46ACCC4CF8:::\nfpr:::::::::" + fpr + ":\n", nil
		}
		return "", nil
	}
	t.Cleanup(func() { aptRun, aptSourceDir, aptKeyDir, aptFetchKey = old, oldSrc, oldKey, oldFetch })
	keySrv := "https://www.postgresql.org/media/keys/ACCC4CF8.asc"
	repos := map[string]AptRepo{"pgdg": {URL: "https://apt.postgresql.org/pub/repos/apt", Suite: "{codename}-pgdg", Components: []string{"main"}, Key: fpr, KeyURL: keySrv}}
	h := New(&strings.Builder{})
	a := pgEntry().withVersion("17")
	if err := h.aptInstall(a, repos, false); err == nil {
		t.Fatal("installed an apt app that isn't from the official catalog")
	}
	a.Official = true
	if err := h.aptInstall(a, repos, false); err != nil {
		t.Fatal(err)
	}
	src, _ := os.ReadFile(filepath.Join(aptSourceDir, "nook-pgdg.sources"))
	if !strings.Contains(string(src), "URIs: https://apt.postgresql.org/pub/repos/apt\n") || !strings.Contains(string(src), "Signed-By: "+filepath.Join(aptKeyDir, "nook-pgdg.asc")) || strings.Contains(string(src), "{codename}") {
		t.Fatalf("sources: %s", src)
	}
	joined := strings.Join(calls, "\n")
	for _, want := range []string{"apt-get update -q", "--no-install-recommends", "postgresql-17", "systemctl mask postgresql@17-main"} {
		if !strings.Contains(joined, want) {
			t.Errorf("no %q in\n%s", want, joined)
		}
	}
	// a key that isn't the pinned one is refused, and nothing is installed
	calls = nil
	os.Remove(filepath.Join(aptKeyDir, "nook-pgdg.asc"))
	r := repos["pgdg"]
	r.Key = strings.Repeat("C", 40)
	if err := h.aptInstall(a, map[string]AptRepo{"pgdg": r}, false); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("wrong key: %v", err)
	}
	if strings.Contains(strings.Join(calls, "\n"), "apt-get install") {
		t.Fatal("installed with a key that doesn't match")
	}
}

func TestAptKeyFilesAndFlatRepos(t *testing.T) {
	a, b, c := strings.Repeat("A", 40), strings.Repeat("B", 40), strings.Repeat("C", 40)
	r := AptRepo{URL: "https://www.collaboraoffice.com/repos/CollaboraOnline/CODE-deb", Suite: "./", Key: b, Keys: []string{a}, KeyURL: "https://k"}
	if err := r.check(); err != nil {
		t.Fatal(err)
	}
	if r.keysMismatch([]string{a, b}) != "" || r.keysMismatch([]string{b}) != "" {
		t.Fatal("the pinned keys, with or without the old one, are fine")
	}
	if !strings.Contains(r.keysMismatch([]string{b, c}), "doesn't pin") {
		t.Fatal("a key the catalog doesn't pin would be trusted for the repository")
	}
	if !strings.Contains(r.keysMismatch([]string{a}), "doesn't hold") {
		t.Fatal("only the old key")
	}
	for _, bad := range []AptRepo{
		{URL: r.URL, Suite: "./", Components: []string{"main"}, Key: b, KeyURL: "https://k"},
		{URL: r.URL, Suite: "stable", Key: b, KeyURL: "https://k"},
		{URL: r.URL, Suite: "../x", Components: []string{"main"}, Key: b, KeyURL: "https://k"},
		{URL: r.URL, Suite: "./", Key: b, Keys: []string{"ACCC4CF8"}, KeyURL: "https://k"},
	} {
		if bad.check() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	old := aptRun
	defer func() { aptRun = old }()
	aptRun = func(env []string, name string, args ...string) (string, error) {
		return "pub:-:2048:1:0C54D189F4BA284D:::\nfpr:::::::::" + a + ":\nsub:-:2048:1:X:::\nfpr:::::::::" + c + ":\npub:-:4096:1:D8915E456E7C440E:::\nfpr:::::::::" + b + ":\n", nil
	}
	if got := keyFingerprints([]byte("x")); len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("primary keys only, every one: %v", got)
	}
}

func TestVerifyAptRepo(t *testing.T) {
	a, b := strings.Repeat("A", 40), strings.Repeat("B", 40)
	old := aptRun
	defer func() { aptRun = old }()
	aptRun = func(env []string, name string, args ...string) (string, error) {
		return "pub:-:4096:1:X:::\nfpr:::::::::" + a + ":\n", nil
	}
	served := map[string]bool{"https://k/key.asc": true, "https://apt.example.org/dists/trixie-pgdg/InRelease": true, "https://flat.example.org/repo/./Release": true}
	var asked []string
	fetch := func(u string) ([]byte, error) {
		asked = append(asked, u)
		if served[u] {
			return []byte("x"), nil
		}
		return nil, fmt.Errorf("404")
	}
	pg := AptRepo{URL: "https://apt.example.org/", Suite: "{codename}-pgdg", Components: []string{"main"}, Key: a, KeyURL: "https://k/key.asc"}
	if err := VerifyAptRepo("pgdg", pg, fetch); err != nil {
		t.Fatal(err)
	}
	flat := AptRepo{URL: "https://flat.example.org/repo", Suite: "./", Key: a, KeyURL: "https://k/key.asc"}
	if err := VerifyAptRepo("flat", flat, fetch); err != nil {
		t.Fatalf("a flat repository with only Release: %v (asked %v)", err, asked)
	}
	for name, c := range map[string]struct {
		id string
		r  AptRepo
	}{
		"wrong key":    {"pgdg", AptRepo{URL: pg.URL, Suite: pg.Suite, Components: pg.Components, Key: b, KeyURL: pg.KeyURL}},
		"key url typo": {"pgdg", AptRepo{URL: pg.URL, Suite: pg.Suite, Components: pg.Components, Key: a, KeyURL: "https://k/kye.asc"}},
		"url typo":     {"pgdg", AptRepo{URL: "https://apt.exmaple.org", Suite: pg.Suite, Components: pg.Components, Key: a, KeyURL: pg.KeyURL}},
		"bad id":       {"PG DG", pg},
	} {
		if err := VerifyAptRepo(c.id, c.r, fetch); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// An app with its own binary can ask for distro packages on the server: checked like apt's, installed with apt-get,
// and only from the official catalog.
func TestServerPackages(t *testing.T) {
	a := CatalogApp{ID: "runners", Name: "Runners", Version: "v0.1.1", Binary: "runners", ServerPackages: []string{"build-essential", "unzip"},
		Files: map[string]string{"run": "#!/bin/sh\nexec ./runners\n"}}
	if err := a.check(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"unzip; rm -rf /"}, {"-oops"}, make([]string, 21)} {
		b := a
		b.ServerPackages = bad
		for i := range b.ServerPackages {
			if b.ServerPackages[i] == "" {
				b.ServerPackages[i] = "pkg"
			}
		}
		if b.check() == nil {
			t.Fatalf("checked out: %v", bad)
		}
	}

	old := aptRun
	defer func() { aptRun = old }()
	var ran []string
	aptRun = func(env []string, name string, args ...string) (string, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return "", nil
	}
	h := &Host{Out: io.Discard}
	if err := h.serverPackages(a); err == nil || len(ran) > 0 {
		t.Fatalf("community catalog: %v %v", err, ran)
	}
	a.Official = true
	if err := h.serverPackages(a); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 2 || ran[0] != "apt-get -o DPkg::Lock::Timeout=300 update -q" || !strings.HasSuffix(ran[1], "--no-install-recommends -o Dpkg::Options::=--force-confold build-essential unzip") {
		t.Fatalf("ran %q", ran)
	}
}

// An app updated by an older nook gets the server packages it lacks, and only those apps run apt.
func TestEnsureServerPackages(t *testing.T) {
	a := CatalogApp{ID: "runners", Official: true, ServerPackages: []string{"build-essential", "unzip"}}
	old := aptRun
	defer func() { aptRun = old }()
	installed := map[string]bool{"unzip": true}
	var ran []string
	aptRun = func(env []string, name string, args ...string) (string, error) {
		if name == "dpkg-query" {
			if installed[args[len(args)-1]] {
				return "install ok installed", nil
			}
			return "", errors.New("no packages found")
		}
		ran = append(ran, name+" "+strings.Join(args, " "))
		return "", nil
	}
	if m := missingServerPackages(a); len(m) != 1 || m[0] != "build-essential" {
		t.Fatalf("missing: %v", m)
	}
	installed["build-essential"] = true
	if m := missingServerPackages(a); len(m) != 0 || len(ran) != 0 {
		t.Fatalf("all there: %v %v", m, ran)
	}
}
