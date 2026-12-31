package core

// Shared services (#12). An app asks for a service by interface name (nook.json "needs"); the admin binds it
// to a provider; the app sees only conventional env vars. Interfaces fix the env names, providers fill the
// values, and a binding may rename them for an app that uses its own names.
//
//	providers: "app:APP/SITE"        an app's service site whose nook.json says "provides": {"alerts": {...}}
//	state:     /etc/nook/bindings.json, /etc/nook/state/APP.services.json (needs/provides seen by sync)
//	env:       /etc/nook/env/APP/services.env (consumer, read-only scope), .../APP/provider/SITE.env (provider)

import (
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/envfile"
	"github.com/sparkstonepdx/nook/internal/names"
)

// Interface is a service contract: the env names a consumer gets.
type Interface struct {
	Name string   `json:"name"`
	Desc string   `json:"desc"`
	Env  []string `json:"env"`
}

// Known interfaces use the names their ecosystems already use. Providers of these must fill exactly these.
var Known = map[string]Interface{
	"postgres":  {"postgres", "a private PostgreSQL database", []string{"DATABASE_URL"}},
	"email":     {"email", "send email as the app's domains", []string{"SMTP_URL"}},
	"alerts":    {"alerts", "POST {title, body, level} to raise an alert", []string{"ALERT_URL", "ALERT_TOKEN"}},
	"analytics": {"analytics", "page-view analytics", []string{"ANALYTICS_URL", "ANALYTICS_TOKEN"}},
	"s3":        {"s3", "S3-compatible object storage", []string{"S3_ENDPOINT", "S3_BUCKET", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"}},
}

// ProvideSpec is what a provider app declares for one interface: env templates using {url} {host} {port} {token}.
// Version is what consumers' constraints are checked against ("17", "8.3"). Provision runs when an app is bound
// (./provision.sh APP, as the provider's user, in its site folder): it sets up what that app needs (a login, a
// database) and prints KEY=value lines for the interface's env names, which override the templates. Deprovision
// runs when the binding goes. Export (./export.sh APP) writes that app's data to stdout and Import reads it on
// stdin, so a consumer can move to another provider with its data (migrate.go).
//
// For static sites (#98): Publish runs on each publish of a bound static site that needs the interface, before
// it goes live (publish_hooks.go); PublishFiles picks which of its files the hook sees (default *.html, *.htm).
// Posts sends the bound static site's POST requests to the provider.
//
// For runtimes (#42, a site of kind runtime): Bin is the folder of the published runtime that goes first on a
// bound app's PATH (default "."), and {bin} in Env is its full path. Links are files nook makes in the published
// runtime pointing at what apt installed (php -> /usr/bin/php8.3). Runtime is set by nook from the site's kind.
type ProvideSpec struct {
	Desc         string            `json:"desc,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	Version      string            `json:"version,omitempty"`
	Provision    string            `json:"provision,omitempty"`
	Deprovision  string            `json:"deprovision,omitempty"`
	Export       string            `json:"export,omitempty"`
	Import       string            `json:"import,omitempty"`
	Publish      string            `json:"publish,omitempty"`
	PublishFiles []string          `json:"publish_files,omitempty"`
	Posts        bool              `json:"posts,omitempty"`
	Bin          string            `json:"bin,omitempty"`
	Links        map[string]string `json:"links,omitempty"`
	Runtime      bool              `json:"runtime,omitempty"`
}

var (
	ifaceRE    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)
	templateRE = regexp.MustCompile(`^[A-Za-z0-9 _./:@?=&%+,{}-]{0,500}$`)
	envNameRE  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
)

func checkServices(m *Manifest) error {
	if len(m.Needs) > 20 || len(m.Provides) > 20 {
		return fmt.Errorf("nook.json: too many needs/provides")
	}
	for _, n := range m.Needs {
		if _, ok := parseNeed(n); !ok {
			return fmt.Errorf("nook.json: bad service %q in needs (a name, optionally @8.3 or >=15)", n)
		}
	}
	if len(m.Provides) > 0 && m.Kind != "service" && m.Kind != "runtime" && m.Kind != "web" && m.Kind != "" {
		return fmt.Errorf("nook.json: only a web site, a service or a runtime can provide services")
	}
	for name, spec := range m.Provides {
		if !ifaceRE.MatchString(name) {
			return fmt.Errorf("nook.json: bad or reserved interface name %q in provides", name)
		}
		spec.Runtime = m.Kind == "runtime" // only nook says what's a runtime
		if spec.Runtime {
			if spec.Provision != "" || spec.Deprovision != "" || spec.Export != "" || spec.Import != "" || spec.Publish != "" || spec.Posts {
				return fmt.Errorf("nook.json: provides %q: a runtime is files, not a process: it has no hooks or posts", name)
			}
			if err := checkRuntimeSpec(spec); err != nil {
				return fmt.Errorf("nook.json: provides %q: %v", name, err)
			}
		} else if spec.Bin != "" || len(spec.Links) > 0 {
			return fmt.Errorf("nook.json: provides %q: bin and links are for runtimes", name)
		}
		m.Provides[name] = spec
		if len(spec.Env) > 20 || len(spec.Env) == 0 && spec.Publish == "" && !spec.Posts && !spec.Runtime {
			return fmt.Errorf("nook.json: provides %q needs 1-20 env entries", name)
		}
		for k, v := range spec.Env {
			if !envNameRE.MatchString(k) || names.ReservedEnv[k] || !templateRE.MatchString(v) {
				return fmt.Errorf("nook.json: provides %q: bad env %s", name, k)
			}
		}
		if known, ok := Known[name]; ok {
			if len(spec.Env) != len(known.Env) {
				return fmt.Errorf("nook.json: %q must provide exactly %s", name, strings.Join(known.Env, ", "))
			}
			for _, k := range known.Env {
				if _, ok := spec.Env[k]; !ok {
					return fmt.Errorf("nook.json: %q must provide exactly %s", name, strings.Join(known.Env, ", "))
				}
			}
		}
		if spec.Version != "" && !versionRE.MatchString(spec.Version) {
			return fmt.Errorf("nook.json: provides %q: version is like 17 or 8.3, not %q", name, spec.Version)
		}
		if len(spec.PublishFiles) > 10 {
			return fmt.Errorf("nook.json: provides %q: at most 10 publish_files patterns", name)
		}
		for _, pat := range spec.PublishFiles {
			if _, err := path.Match(pat, ""); err != nil || pat == "" || strings.Contains(pat, "/") || len(pat) > 40 {
				return fmt.Errorf("nook.json: provides %q: publish_files are file name patterns like *.html, not %q", name, pat)
			}
		}
		for _, hook := range []string{spec.Provision, spec.Deprovision, spec.Export, spec.Import, spec.Publish} {
			if hook != "" && (!hookRE.MatchString(hook) || strings.Contains(hook, "..")) {
				return fmt.Errorf("nook.json: provides %q: hooks are scripts in the site folder, like ./provision.sh, not %q", name, hook)
			}
		}
		if len(spec.Desc) > 200 {
			spec.Desc = spec.Desc[:200]
			m.Provides[name] = spec
		}
	}
	return nil
}

// ---- what sync saw ----

type appServices struct {
	Needs    map[string][]string               `json:"needs"`    // site -> interfaces
	Provides map[string]map[string]ProvideSpec `json:"provides"` // site -> interface -> spec
}

func servicesStatePath(app string) string {
	return filepath.Join(config.StateDir, app+".services.json")
}

func readAppServices(app string) appServices {
	var a appServices
	if b, err := os.ReadFile(servicesStatePath(app)); err == nil {
		json.Unmarshal(b, &a)
	}
	if a.Needs == nil {
		a.Needs = map[string][]string{}
	}
	if a.Provides == nil {
		a.Provides = map[string]map[string]ProvideSpec{}
	}
	return a
}

// recordServices stores what sync found; returns true when a provider's offer changed.
func recordServices(app string, a appServices) bool {
	old := readAppServices(app)
	b, _ := json.Marshal(a)
	ob, _ := json.Marshal(old)
	if string(b) == string(ob) {
		return false
	}
	config.WriteAtomic(servicesStatePath(app), b, 0o600)
	pb, _ := json.Marshal(a.Provides)
	opb, _ := json.Marshal(old.Provides)
	return string(pb) != string(opb)
}

// ---- bindings ----

type Binding struct {
	App       string            `json:"app"`       // consumer
	Interface string            `json:"interface"` // e.g. postgres, alerts
	Provider  string            `json:"provider"`  // "app:APP/SITE"
	As        map[string]string `json:"as,omitempty"`
	Token     string            `json:"token,omitempty"`
	Values    map[string]string `json:"values,omitempty"` // what the provider's provision hook printed
	Created   int64             `json:"created"`
}

func readBindings() []Binding {
	var bs []Binding
	if b, err := os.ReadFile(config.BindingsFile); err == nil {
		json.Unmarshal(b, &bs)
	}
	return bs
}

func writeBindings(bs []Binding) error {
	sort.Slice(bs, func(i, j int) bool {
		if bs[i].App != bs[j].App {
			return bs[i].App < bs[j].App
		}
		return bs[i].Interface < bs[j].Interface
	})
	b, _ := json.MarshalIndent(bs, "", "  ")
	return config.WriteAtomic(config.BindingsFile, b, 0o600)
}

// Provider is one place an interface can come from.
type Provider struct {
	ID        string            `json:"id"`
	Interface string            `json:"interface"`
	Desc      string            `json:"desc"`
	Version   string            `json:"version,omitempty"`
	Ready     bool              `json:"ready"`
	Runtime   bool              `json:"runtime,omitempty"`
	Note      string            `json:"note,omitempty"`
	Env       map[string]string `json:"-"`
	spec      ProvideSpec
	app, site string
	port      int
}

// Providers lists every provider available now.
func Providers() []Provider {
	var out []Provider
	for _, app := range Apps() {
		for site, offers := range readAppServices(app).Provides {
			port := PortOf(app, site)
			for iface, spec := range offers {
				desc := spec.Desc
				if desc == "" {
					if k, ok := Known[iface]; ok {
						desc = k.Desc
					}
				}
				p := Provider{ID: "app:" + app + "/" + site, Interface: iface, Desc: desc, Version: spec.Version, Ready: port > 0, Env: spec.Env, spec: spec, app: app, site: site, port: port}
				switch {
				case spec.Runtime:
					p.Ready, p.Runtime = runtimePublished(app, site), true
					if !p.Ready {
						p.Note = "not published"
					}
				case port == 0:
					p.Note = "not running"
				}
				out = append(out, p)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Interface+out[i].ID < out[j].Interface+out[j].ID })
	return out
}

func findProvider(id, iface string) (Provider, bool) {
	for _, p := range Providers() {
		if p.ID == id && p.Interface == iface {
			return p, true
		}
	}
	return Provider{}, false
}

// InterfaceEnv is the env names a binding of iface from provider p gives the consumer (before renames).
func interfaceEnv(p Provider) []string {
	if k, ok := Known[p.Interface]; ok {
		return k.Env
	}
	var ks []string
	for k := range p.Env {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// Bind connects app to provider for iface. as renames env vars ("DATABASE_URL" -> "PG_URL").
func (h *Host) Bind(app, iface, providerID string, as map[string]string) error {
	if err := notInAnyMove(app); err != nil {
		return err
	}
	if _, err := LookupApp(app); err != nil {
		return err
	}
	if !ifaceRE.MatchString(iface) {
		return fmt.Errorf("bad service name %q", iface)
	}
	wants := consumerNeeds(app, iface)
	if providerID == "" {
		providerID = h.defaultProvider(iface, wants)
		if providerID == "" {
			return fmt.Errorf("nothing provides %s yet", needsText(iface, wants))
		}
	}
	p, ok := findProvider(providerID, iface)
	if !ok {
		return fmt.Errorf("%s doesn't provide %q", providerID, iface)
	}
	if err := notMoving(p.app); err != nil {
		return err
	}
	if p.app == app {
		return fmt.Errorf("an app can't bind to its own service; it can reach it already")
	}
	for _, w := range wants {
		if !w.accepts(p.Version) {
			return fmt.Errorf("%s needs %s; %s provides %s", app, w, providerID, cmp.Or(p.Version, "no stated version"))
		}
	}
	names := map[string]bool{}
	for _, k := range interfaceEnv(p) {
		names[k] = true
	}
	for from, to := range as {
		if !names[from] {
			return fmt.Errorf("%q isn't one of %s's env names", from, iface)
		}
		if !envNameRE.MatchString(to) || envfile.Check(to, "") != nil {
			return fmt.Errorf("can't rename to %q", to)
		}
	}
	unlock, err := Lock()
	if err != nil {
		return err
	}
	bs := readBindings()
	var keep []Binding
	var old *Binding
	for _, b := range bs {
		if b.App == app && b.Interface == iface {
			bb := b
			old = &bb
			continue
		}
		keep = append(keep, b)
	}
	b := Binding{App: app, Interface: iface, Provider: providerID, As: as, Created: time.Now().Unix()}
	raw := make([]byte, 24)
	rand.Read(raw)
	b.Token = base64.RawURLEncoding.EncodeToString(raw)
	if p.spec.Provision != "" {
		h.say("%s is setting up %s for %s", providerID, iface, app)
		vals, err := provision(p, b)
		if err != nil {
			unlock()
			return fmt.Errorf("%s couldn't set up %s for %s: %v", providerID, iface, app, err)
		}
		b.Values = vals
	}
	if err := writeBindings(append(keep, b)); err != nil {
		unlock()
		return err
	}
	unlock()
	h.say("bound %s to %s from %s", app, iface, providerID)
	if old != nil && old.Provider != providerID { // moved to another provider: the old one lets it go
		h.deprovision(*old)
		oa, osite := splitAppProvider(old.Provider)
		writeProviderEnv(oa, osite)
	}
	if err := h.applyBindings(app, p.app, p.site); err != nil {
		return err
	}
	return h.resyncStatic(app, p.spec)
}

// resyncStatic publishes app's sites again when a provider that works on them came or went: one that works on
// static sites (#98), or a runtime, which changes the app's PATH.
func (h *Host) resyncStatic(app string, spec ProvideSpec) error {
	if spec.Publish == "" && !spec.Posts && !spec.Runtime {
		return nil
	}
	return h.Sync(app)
}

// Unbind removes app's binding for iface. Data (a database) stays; only the connection goes.
func (h *Host) Unbind(app, iface string) error {
	if err := notInAnyMove(app); err != nil {
		return err
	}
	unlock, err := Lock()
	if err != nil {
		return err
	}
	var keep []Binding
	var gone *Binding
	for _, b := range readBindings() {
		if b.App == app && b.Interface == iface {
			bb := b
			gone = &bb
			continue
		}
		keep = append(keep, b)
	}
	if gone == nil {
		unlock()
		return fmt.Errorf("%s has no %s binding", app, iface)
	}
	err = writeBindings(keep)
	unlock()
	if err != nil {
		return err
	}
	h.say("unbound %s from %s (%s)", app, iface, gone.Provider)
	h.deprovision(*gone)
	papp, psite := splitAppProvider(gone.Provider)
	if err := h.applyBindings(app, papp, psite); err != nil {
		return err
	}
	return h.resyncStatic(app, readAppServices(papp).Provides[psite][iface])
}

func splitAppProvider(id string) (string, string) {
	rest, ok := strings.CutPrefix(id, "app:")
	if !ok {
		return "", ""
	}
	a, s, _ := strings.Cut(rest, "/")
	return a, s
}

// defaultProvider is the one ready provider of iface that meets every constraint, or of several, the one with the
// newest version. "" when there's none, or a tie.
func (h *Host) defaultProvider(iface string, wants []need) string {
	var best []Provider
	for _, p := range Providers() {
		if p.Interface != iface || !p.Ready || !acceptsAll(wants, p.Version) {
			continue
		}
		switch {
		case len(best) == 0 || versionCmp(p.Version, best[0].Version) > 0:
			best = []Provider{p}
		case versionCmp(p.Version, best[0].Version) == 0:
			best = append(best, p)
		}
	}
	if len(best) == 1 {
		return best[0].ID
	}
	return ""
}

// applyBindings rewrites the consumer's services.env and the provider's client list, refreshes the
// firewall, and restarts what loads them.
func (h *Host) applyBindings(consumer, provApp, provSite string) error {
	if err := writeConsumerEnv(consumer); err != nil {
		return err
	}
	if provApp != "" {
		writeProviderEnv(provApp, provSite)
	}
	applyFirewall()
	h.restartSites(consumer, RunningSites(consumer))
	if provApp != "" && PortOf(provApp, provSite) > 0 {
		h.restartSites(provApp, []string{provSite})
	}
	return nil
}

func servicesEnvPath(app string) string { return filepath.Join(config.EnvDir, app, "services.env") }
func providerEnvPath(app, site string) string {
	return filepath.Join(config.EnvDir, app, "provider", site+".env")
}

func writeConsumerEnv(app string) error {
	v := envfile.Parse("")
	for _, b := range readBindings() {
		if b.App != app {
			continue
		}
		for k, val := range bindingValues(b) {
			if to, ok := b.As[k]; ok {
				k = to
			}
			v.Set(k, val)
		}
	}
	path := servicesEnvPath(app)
	if v.Len() == 0 {
		os.Remove(path)
		return nil
	}
	os.MkdirAll(filepath.Dir(path), 0o700)
	return config.WriteAtomic(path, []byte(envfile.Format(v, "managed by nook from service bindings; change them on the dashboard's Services page")), 0o600)
}

// bindingValues fills in a binding's env (before renames).
func bindingValues(b Binding) map[string]string {
	out := map[string]string{}
	papp, psite := splitAppProvider(b.Provider)
	spec, ok := readAppServices(papp).Provides[psite][b.Interface]
	if !ok {
		return out
	}
	port := strconv.Itoa(PortOf(papp, psite))
	r := strings.NewReplacer("{url}", "http://127.0.0.1:"+port, "{host}", "127.0.0.1", "{port}", port, "{token}", b.Token, "{bin}", runtimeBin(papp, psite, spec))
	for k, t := range spec.Env {
		out[k] = r.Replace(t)
	}
	for k, v := range b.Values { // what provisioning printed (only names the interface has, checked when stored)
		out[k] = v
	}
	return out
}

// writeProviderEnv gives a provider site NOOK_CLIENTS: {"app": "token", ...} for each interface it serves.
func writeProviderEnv(app, site string) {
	clients := map[string]map[string]string{} // interface -> app -> token
	for _, b := range readBindings() {
		if b.Provider == "app:"+app+"/"+site {
			if clients[b.Interface] == nil {
				clients[b.Interface] = map[string]string{}
			}
			clients[b.Interface][b.App] = b.Token
		}
	}
	path := providerEnvPath(app, site)
	if len(clients) == 0 {
		os.Remove(path)
		return
	}
	j, _ := json.Marshal(clients)
	v := envfile.Parse("")
	v.Set("NOOK_CLIENTS", string(j))
	os.MkdirAll(filepath.Dir(path), 0o700)
	config.WriteAtomic(path, []byte(envfile.Format(v, "managed by nook: the apps bound to this service and their tokens, by interface")), 0o600)
}

// bindingFirewall is the extra "provider port . consumer uid" pairs bindings allow.
func bindingFirewall() []string {
	var out []string
	for _, b := range readBindings() {
		papp, psite := splitAppProvider(b.Provider)
		if papp == "" {
			continue
		}
		if _, offered := readAppServices(papp).Provides[psite][b.Interface]; !offered {
			continue // the provider stopped offering it: no way in
		}
		port := PortOf(papp, psite)
		u, err := LookupApp(b.App)
		if port == 0 || err != nil {
			continue
		}
		out = append(out, fmt.Sprintf("%d . %d", port, u.UID))
	}
	return out
}

// dropAppBindings removes every binding where app is the consumer, and every binding to its services.
func (h *Host) dropAppBindings(app string) {
	var keep []Binding
	affected := map[string]bool{}
	for _, b := range readBindings() {
		papp, _ := splitAppProvider(b.Provider)
		if b.App == app || papp == app {
			if b.App != app {
				affected[b.App] = true
			} else if papp != app {
				h.deprovision(b) // a consumer going: its provider lets it go
			}
			continue
		}
		keep = append(keep, b)
	}
	writeBindings(keep)
	os.Remove(servicesStatePath(app))
	for a := range affected {
		writeConsumerEnv(a)
	}
}

// ---- for the dashboard ----

type ServicesView struct {
	Apps       []string     `json:"apps"`
	Interfaces []Interface  `json:"interfaces"`
	Providers  []Provider   `json:"providers"`
	Bindings   []BindingRow `json:"bindings"`
	Requests   []Request    `json:"requests"`
	Migrations []Migration  `json:"migrations"`
}

type BindingRow struct {
	Binding
	Env   []string        `json:"env"` // names the app sees
	Ready bool            `json:"ready"`
	Moves []MigrateTarget `json:"moves,omitempty"` // providers it can move to with its data
}

type Request struct {
	App       string   `json:"app"`
	Interface string   `json:"interface"`
	Wants     string   `json:"wants,omitempty"` // its version constraints, like ">=15"
	Sites     []string `json:"sites"`
	Optional  bool     `json:"optional,omitempty"` // every site that asks works without it
}

func ServicesOverview() ServicesView {
	v := ServicesView{Apps: Apps(), Providers: Providers(), Bindings: []BindingRow{}, Requests: []Request{}, Migrations: Migrations()}
	if v.Apps == nil {
		v.Apps = []string{}
	}
	seen := map[string]bool{}
	for _, k := range Known {
		v.Interfaces = append(v.Interfaces, k)
		seen[k.Name] = true
	}
	for _, p := range v.Providers {
		if !seen[p.Interface] {
			v.Interfaces = append(v.Interfaces, Interface{Name: p.Interface, Desc: p.Desc, Env: interfaceEnv(p)})
			seen[p.Interface] = true
		}
	}
	sort.Slice(v.Interfaces, func(i, j int) bool { return v.Interfaces[i].Name < v.Interfaces[j].Name })
	bound := map[string]bool{}
	for _, b := range readBindings() {
		bound[b.App+"/"+b.Interface] = true
		row := BindingRow{Binding: b, Env: []string{}} // [] not null: the page lists it
		row.Token = ""
		for k := range bindingValues(b) {
			if to, ok := b.As[k]; ok {
				k = to
			}
			row.Env = append(row.Env, k)
		}
		sort.Strings(row.Env)
		if p, ok := findProvider(b.Provider, b.Interface); ok {
			row.Ready = p.Ready
		}
		row.Moves = migrateTargets(b, v.Providers)
		v.Bindings = append(v.Bindings, row)
	}
	for _, app := range Apps() {
		want := map[string][]string{}
		required := map[string]bool{} // any site that can't do without it
		for site, needs := range readAppServices(app).Needs {
			for _, n := range needs {
				if nd, ok := parseNeed(n); ok {
					want[nd.Name] = append(want[nd.Name], site)
					required[nd.Name] = required[nd.Name] || !nd.Optional
				}
			}
		}
		for iface, sites := range want {
			if !bound[app+"/"+iface] {
				sort.Strings(sites)
				r := Request{App: app, Interface: iface, Sites: sites, Optional: !required[iface]}
				if w := consumerNeeds(app, iface); len(w) > 0 {
					r.Wants = strings.TrimPrefix(needsText(iface, w), iface)
				}
				v.Requests = append(v.Requests, r)
			}
		}
	}
	sort.Slice(v.Requests, func(i, j int) bool {
		return v.Requests[i].App+v.Requests[i].Interface < v.Requests[j].App+v.Requests[j].Interface
	})
	return v
}
