package core

// An app's own docs (nook.json "docs": a Markdown file in the site folder), shown on the dashboard to admins and to
// people who may use the app. nook fills in what differs between servers, so a guide shows the real address:
//
//	{{app}}  {{host}}  {{url}}      the app's name on this server; the address of the site the docs came with
//	{{host:SITE}}  {{url:SITE}}     another of the app's sites
//	{{setting:KEY}}                 one of the app's settings, as the site gets it

import (
	"cmp"
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/sparkstonepdx/nook/internal/caddyfile"
	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/envfile"
	"github.com/sparkstonepdx/nook/internal/names"
)

const (
	MaxDocsBytes  = 128 << 10
	storeDocsFile = "docs.md" // where a store app's docs go in its site folder
)

var docsPlaceholderRE = regexp.MustCompile(`\{\{\s*(app|host|url|setting)(?::([A-Za-z0-9._-]+))?\s*\}\}`)

type AppDocs struct {
	Site string `json:"site"`
	URL  string `json:"url,omitempty"` // the site's address, when it's live
	Text string `json:"text"`
}

type AppDocsView struct {
	Docs []AppDocs `json:"docs"`
	URLs []string  `json:"urls"` // every live address of the app, previews left out
}

// docsValues is what an app's docs can show.
type docsValues struct {
	app     string
	site    string
	hosts   map[string]string // site -> its address, for live sites
	setting func(key string) (string, bool)
}

// fill puts the values in. What isn't there yet is said in words, so a guide never shows a raw placeholder or an
// address that doesn't work.
func (v docsValues) fill(text string) string {
	return docsPlaceholderRE.ReplaceAllStringFunc(text, func(placeholder string) string {
		m := docsPlaceholderRE.FindStringSubmatch(placeholder)
		what, name := m[1], m[2]
		switch what {
		case "app":
			return v.app
		case "host", "url":
			host := v.hosts[cmp.Or(name, v.site)]
			if host == "" {
				return "(no address yet)"
			}
			if what == "url" {
				return "https://" + host
			}
			return host
		default:
			value, _ := v.setting(name)
			return cmp.Or(value, "(not set)")
		}
	})
}

// checkDocs checks a catalog entry's docs. They may name only settings the entry lists, and never a secret one:
// everyone who may use the app can read them.
func (a CatalogApp) checkDocs() error {
	if len(a.Docs) > MaxDocsBytes {
		return fmt.Errorf("catalog entry %s: docs are up to %d KB", a.ID, MaxDocsBytes>>10)
	}
	if _, taken := a.Files[storeDocsFile]; taken && a.Docs != "" {
		return fmt.Errorf("catalog entry %s: docs are written to %s, so files can't have one", a.ID, storeDocsFile)
	}
	for _, m := range docsPlaceholderRE.FindAllStringSubmatch(a.Docs, -1) {
		if m[1] != "setting" {
			continue
		}
		i := slices.IndexFunc(a.Env, func(f EnvField) bool { return f.Key == m[2] })
		if i < 0 {
			return fmt.Errorf("catalog entry %s: its docs show the setting %q, which it doesn't have", a.ID, m[2])
		}
		if a.Env[i].Secret {
			return fmt.Errorf("catalog entry %s: its docs show %s, which is secret", a.ID, m[2])
		}
	}
	return nil
}

// liveHosts is the address of each of the app's live sites.
func liveHosts(app string, sites []string, baseDomain string) map[string]string {
	b, _ := os.ReadFile(path.Join(config.CaddyAppsDir, app+".caddy"))
	live, _ := caddyfile.Hosts(string(b))
	hosts := map[string]string{}
	for _, site := range sites {
		if host := names.HostOf(site, baseDomain); slices.Contains(live, host) {
			hosts[site] = host
		}
	}
	return hosts
}

// siteSettings reads settings the way systemd gives them to the site: later files win.
func siteSettings(app, site string) func(string) (string, bool) {
	merged := envfile.New()
	for _, file := range envFiles(app, site) {
		b, _ := os.ReadFile(file)
		vars := envfile.Parse(string(b))
		for _, key := range vars.Keys() {
			value, _ := vars.Get(key)
			merged.Set(key, value)
		}
	}
	return merged.Get
}

// ReadAppDocs is the docs of each of the app's sites that has some, filled in. Previews are left out.
func ReadAppDocs(app string) (AppDocsView, error) {
	view := AppDocsView{Docs: []AppDocs{}, URLs: []string{}}
	u, err := LookupApp(app)
	if err != nil {
		return view, err
	}
	baseDomain := config.Load().BaseDomain
	sites := slices.DeleteFunc(SiteNames(app), func(site string) bool { _, _, preview := names.PreviewOf(site, baseDomain); return preview })
	slices.Sort(sites)
	hosts := liveHosts(app, sites, baseDomain)
	for _, site := range sites {
		address := ""
		if hosts[site] != "" {
			address = "https://" + hosts[site]
			view.URLs = append(view.URLs, address)
		}
		text, err := u.AsApp(MaxDocsBytes, "internal-read-docs", site)
		if err != nil {
			return view, fmt.Errorf("reading the docs of %s: %v", site, err)
		}
		if strings.TrimSpace(string(text)) == "" {
			continue
		}
		values := docsValues{app: app, site: site, hosts: hosts, setting: siteSettings(app, site)}
		view.Docs = append(view.Docs, AppDocs{Site: site, URL: address, Text: values.fill(string(text))})
	}
	return view, nil
}
