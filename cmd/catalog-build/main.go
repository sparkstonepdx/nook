// catalog-build turns a catalog repo's apps/*.json into the store's index.json: for each app it finds the
// release (the latest, or a pinned tag) on GitHub, picks the asset for each architecture by pattern,
// downloads it and pins its sha256. Icons and screenshots (images/<app>/*.png or .jpg in the repo) are
// pinned the same way. An app's scripts can be files in a folder beside its entry (apps/<app>/run) instead of text
// under "files". Catalog repos (sparkstonepdx/nook-catalog, and community ones copied
// from it) run it from their workflow, then sign and publish the index to their dist branch.
//
//	go run github.com/sparkstonepdx/nook/cmd/catalog-build@latest apps > index.json   (GITHUB_TOKEN raises the API rate limit)
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/sparkstonepdx/nook/internal/core"
	"github.com/sparkstonepdx/nook/internal/names"
)

type source struct {
	core.CatalogApp
	Docs   string `json:"docs"` // the Markdown file's path in the repo; the index gets its text
	Source struct {
		GitHub  string            `json:"github"`    // owner/repo
		Tag     string            `json:"tag"`       // pin a release; default: the latest
		Prefix  string            `json:"tagPrefix"` // the newest release whose tag starts with this (several apps released from one repo, like push-v1.2.0: "push-")
		Assets  map[string]string `json:"assets"`    // GOARCH -> regexp for the asset name
		Format  string            `json:"format"`    // tar.gz, zip, gz or raw
		Version string            `json:"version"`   // regexp with one group to take the version from the tag (default: the tag)
	} `json:"source"`
}

type release struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

var client = &http.Client{Timeout: 10 * time.Minute}

func get(url string, accept string) ([]byte, error) {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "nook-catalog-build")
	if t := os.Getenv("GITHUB_TOKEN"); t != "" && strings.HasPrefix(url, "https://api.github.com/") {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 500<<20))
}

// pin reads an image from the catalog repo (paths are relative to the repo root, the apps folder's parent)
// and fills in its hash and size. The workflow publishes images/ to dist next to index.json.
func pin(root string, img *core.Image) error {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(img.Path)))
	if err != nil {
		return err
	}
	if len(b) > core.MaxImageBytes {
		return fmt.Errorf("%s: %d KB, keep images under %d KB", img.Path, len(b)>>10, core.MaxImageBytes>>10)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("%s: %v (PNG or JPEG only)", img.Path, err)
	}
	sum := sha256.Sum256(b)
	img.SHA256, img.Width, img.Height = hex.EncodeToString(sum[:]), cfg.Width, cfg.Height
	return nil
}

// readDocs reads an app's docs from the catalog repo (paths are relative to the repo root).
func readDocs(root, file string) (string, error) {
	if file == "" {
		return "", nil
	}
	if !names.DocsPath(file) {
		return "", fmt.Errorf("docs is a Markdown file in this repo, like packages/push/docs.md, not %q", file)
	}
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
	return string(b), err
}

// addFiles adds the files in the folder beside an entry (apps/postgres/run beside apps/postgres.json) to its "files",
// under their own names.
func addFiles(a *core.CatalogApp, path string) error {
	folder := strings.TrimSuffix(path, ".json")
	entries, err := os.ReadDir(folder)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if a.Files == nil {
		a.Files = map[string]string{}
	}
	for _, entry := range entries {
		file := filepath.Join(folder, entry.Name())
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s isn't a file: only files go in an app's folder", file)
		}
		if _, both := a.Files[entry.Name()]; both {
			return fmt.Errorf("%s is also in \"files\" in %s: keep one", file, path)
		}
		body, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		a.Files[entry.Name()] = string(body)
	}
	return nil
}

// foldersWithoutApp is each folder in dir that no entry uses, like one left behind when its app was renamed.
func foldersWithoutApp(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var left []string
	for _, entry := range entries {
		folder := filepath.Join(dir, entry.Name())
		if _, err := os.Stat(folder + ".json"); entry.IsDir() && err != nil {
			left = append(left, folder)
		}
	}
	return left
}

func build(path string) (core.CatalogApp, error) {
	var s source
	b, err := os.ReadFile(path)
	if err != nil {
		return core.CatalogApp{}, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return core.CatalogApp{}, fmt.Errorf("%s: %v", path, err)
	}
	a := s.CatalogApp
	if a.Docs, err = readDocs(filepath.Dir(filepath.Dir(path)), s.Docs); err != nil {
		return a, fmt.Errorf("%s: %v", path, err)
	}
	if err := addFiles(&a, path); err != nil {
		return a, err
	}
	if a.Apt != nil { // from apt: nothing to download or pin; the newest major stands for the version
		if a.Version == "" && len(a.Versions) > 0 {
			a.Version = a.Versions[len(a.Versions)-1]
		}
		if err := pinImages(filepath.Dir(filepath.Dir(path)), &a, path); err != nil {
			return a, err
		}
		return a, core.CheckCatalogApp(a)
	}
	if s.Source.GitHub == "" || len(s.Source.Assets) == 0 {
		return a, fmt.Errorf("%s: source.github and source.assets are required", path)
	}
	if a.Repo == "" {
		a.Repo = "https://github.com/" + s.Source.GitHub
	}
	if err := pinImages(filepath.Dir(filepath.Dir(path)), &a, path); err != nil {
		return a, err
	}
	url := "https://api.github.com/repos/" + s.Source.GitHub + "/releases/latest"
	if s.Source.Tag != "" {
		url = "https://api.github.com/repos/" + s.Source.GitHub + "/releases/tags/" + s.Source.Tag
	}
	var r release
	if s.Source.Prefix != "" && s.Source.Tag == "" {
		var err error
		if r, err = newestWithPrefix(s.Source.GitHub, s.Source.Prefix); err != nil {
			return a, fmt.Errorf("%s: %v", path, err)
		}
	} else {
		rb, err := get(url, "application/vnd.github+json")
		if err != nil {
			return a, err
		}
		if err := json.Unmarshal(rb, &r); err != nil {
			return a, err
		}
	}
	a.Version = r.TagName
	if s.Source.Prefix != "" && s.Source.Version == "" {
		a.Version = strings.TrimPrefix(r.TagName, s.Source.Prefix) // "push-" + push-v1.2.0 -> v1.2.0
	}
	if s.Source.Version != "" {
		if m := regexp.MustCompile(s.Source.Version).FindStringSubmatch(r.TagName); len(m) > 1 {
			a.Version = m[1]
		}
	}
	format := s.Source.Format
	if format == "" {
		format = "tar.gz"
	}
	a.Artifacts = map[string]core.Artifact{}
	for arch, pattern := range s.Source.Assets {
		re := regexp.MustCompile(pattern)
		found := false
		for _, as := range r.Assets {
			if !re.MatchString(as.Name) {
				continue
			}
			data, err := get(as.URL, "application/octet-stream")
			if err != nil {
				return a, err
			}
			sum := sha256.Sum256(data)
			a.Artifacts[arch] = core.Artifact{URL: as.URL, SHA256: hex.EncodeToString(sum[:]), Format: format}
			fmt.Fprintf(os.Stderr, "%s %s %s: %s %x\n", a.ID, a.Version, arch, as.Name, sum[:6])
			found = true
			break
		}
		if !found {
			return a, fmt.Errorf("%s %s: no asset matches %q for %s", a.ID, r.TagName, pattern, arch)
		}
	}
	return a, core.CheckCatalogApp(a)
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: catalog-build DIR > index.json")
		os.Exit(2)
	}
	files, _ := filepath.Glob(filepath.Join(os.Args[1], "*.json"))
	sort.Strings(files)
	c := core.Catalog{Generated: time.Now().UTC().Format(time.RFC3339)}
	// third-party apt repositories, defined once beside the apps (repos.json), pinned by key fingerprint
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Clean(os.Args[1])), "repos.json")); err == nil {
		if err := json.Unmarshal(b, &c.Repos); err != nil {
			fmt.Fprintln(os.Stderr, "error: repos.json:", err)
			os.Exit(1)
		}
	}
	failed := false
	ids := make([]string, 0, len(c.Repos))
	for id := range c.Repos {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := core.VerifyAptRepo(id, c.Repos[id], func(u string) ([]byte, error) { return get(u, "*/*") }); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			failed = true
		}
	}
	for _, folder := range foldersWithoutApp(os.Args[1]) {
		fmt.Fprintf(os.Stderr, "error: %s has no %s.json beside it\n", folder, filepath.Base(folder))
		failed = true
	}
	for _, f := range files {
		a, err := build(f)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			failed = true
			continue
		}
		c.Apps = append(c.Apps, a)
	}
	for _, a := range c.Apps {
		if a.Apt != nil && a.Apt.Repo != "" {
			if _, ok := c.Repos[a.Apt.Repo]; !ok {
				fmt.Fprintf(os.Stderr, "error: %s uses the apt repository %q, which repos.json doesn't define\n", a.ID, a.Apt.Repo)
				failed = true
			}
		}
	}
	if failed {
		os.Exit(1)
	}
	out, err := core.EncodeCatalog(c)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	os.Stdout.Write(append(out, '\n'))
}

// newestWithPrefix is the newest published (not draft, not prerelease) release whose tag starts with prefix. GitHub
// lists releases newest first.
func newestWithPrefix(repo, prefix string) (release, error) {
	for page := 1; page <= 5; page++ {
		b, err := get(fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=100&page=%d", repo, page), "application/vnd.github+json")
		if err != nil {
			return release{}, err
		}
		var rs []release
		if err := json.Unmarshal(b, &rs); err != nil {
			return release{}, err
		}
		if r, ok := pickPrefix(rs, prefix); ok {
			return r, nil
		}
		if len(rs) < 100 {
			break
		}
	}
	return release{}, fmt.Errorf("no release in %s with a tag starting %q", repo, prefix)
}

func pickPrefix(rs []release, prefix string) (release, bool) {
	for _, r := range rs {
		if !r.Draft && !r.Prerelease && strings.HasPrefix(r.TagName, prefix) {
			return r, true
		}
	}
	return release{}, false
}

// pinImages records each icon and screenshot's hash and size.
func pinImages(root string, a *core.CatalogApp, path string) error {
	if a.Icon != nil {
		if err := pin(root, a.Icon); err != nil {
			return fmt.Errorf("%s: icon: %v", path, err)
		}
	}
	for i := range a.Screenshots {
		if a.Screenshots[i].Alt == "" {
			return fmt.Errorf("%s: screenshot %s needs alt text", path, a.Screenshots[i].Path)
		}
		if err := pin(root, &a.Screenshots[i]); err != nil {
			return fmt.Errorf("%s: screenshot: %v", path, err)
		}
	}
	return nil
}
