package core

// What a catalog entry is (CatalogApp, its images and artifacts), checking one, and finding one by id.

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/sparkstonepdx/nook/internal/names"
	"github.com/sparkstonepdx/nook/internal/update"
)

type EnvField struct {
	Key      string `json:"key"`
	Desc     string `json:"desc,omitempty"`
	Default  string `json:"default,omitempty"`
	Secret   bool   `json:"secret,omitempty"`
	Required bool   `json:"required,omitempty"`
}

type Artifact struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Format string `json:"format"` // tar.gz, zip, gz (one gzipped file) or raw
}

type CatalogApp struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Description  string              `json:"description"`
	Homepage     string              `json:"homepage,omitempty"`
	Repo         string              `json:"repo,omitempty"` // the original project's source, set by catalog-build from source.github
	Icon         *Image              `json:"icon,omitempty"`
	Screenshots  []Image             `json:"screenshots,omitempty"`
	License      string              `json:"license,omitempty"`
	Version      string              `json:"version"`
	Nook         string              `json:"nook,omitempty"`         // the oldest nook it works on, like 1.64.0 (catalog_index.go)
	Experimental bool                `json:"experimental,omitempty"` // new or little tested: the store says so, and nothing else changes
	Kind         string              `json:"kind,omitempty"`         // web (default), service, cron, runtime
	Site         string              `json:"site,omitempty"`         // default site name (default: the id)
	Schedule     string              `json:"schedule,omitempty"`
	Health       string              `json:"health,omitempty"`    // path answering < 400 when it's up
	GRPC         bool                `json:"grpc,omitempty"`      // gRPC requests go to it over h2c
	Auth         string              `json:"auth,omitempty"`      // "nook-token": only requests with a deploy token from this server; "nook-login": those or a nook login
	Open         []string            `json:"open,omitempty"`      // with auth: paths that skip the token check
	OwnTokens    bool                `json:"ownTokens,omitempty"` // with auth: the app checks tokens that aren't nook's
	Tokens       *TokenSpec          `json:"tokens,omitempty"`    // with auth: tokens nook makes and checks for the app (apptokens.go)
	Listen       string              `json:"listen,omitempty"`    // "any": may listen on ports outside nook's app range (CI runners)
	Ports        []PublicPort        `json:"ports,omitempty"`     // public ports it listens on itself (mail); installing grants them
	Memory       string              `json:"memory,omitempty"`
	CPU          string              `json:"cpu,omitempty"`
	Tasks        string              `json:"tasks,omitempty"` // processes and threads, all together (TasksMax); a build runner needs thousands
	Needs        []string            `json:"needs,omitempty"`
	Env          []EnvField          `json:"env,omitempty"`
	Binary       string              `json:"binary,omitempty"`    // executable's file name inside the artifact (none for an apt app)
	Files        map[string]string   `json:"files,omitempty"`     // more files for the site folder (run, config ...)
	Artifacts    map[string]Artifact `json:"artifacts,omitempty"` // by GOARCH
	Backup       *BackupSpec         `json:"backup,omitempty"`    // what a backup runs first, and leaves out (backup.go)
	Docs         string              `json:"docs,omitempty"`      // how to use it, as Markdown (appdocs.go); in the catalog repo, the path of the file

	// An app whose files come from apt (#42), official catalog only: apt runs package scripts as root.
	Apt      *AptSource `json:"apt,omitempty"`
	Versions []string   `json:"versions,omitempty"` // majors to choose from ("16", "17"): each install is its own app, named ID-VERSION
	Mask     []string   `json:"mask,omitempty"`     // the distro's own units to mask (postgresql@{version}-main): nook runs it instead
	// Debian packages from the distro's own repositories that an app with its own release binary needs on the
	// server (a CI runner's build-essential): installed with it and on every update, never removed (other apps may
	// use them). Official catalog only.
	ServerPackages []string               `json:"serverPackages,omitempty"`
	Provides       map[string]ProvideSpec `json:"provides,omitempty"` // a service: what it provides (services.go), written to its nook.json

	// Set by nook from the catalog it was read from; whatever a catalog says here is overwritten.
	Catalog     string `json:"catalog,omitempty"`
	CatalogName string `json:"catalogName,omitempty"`
	Official    bool   `json:"official,omitempty"`
	// This nook is older than Nook says, so the entry is only its listing and can't be installed or updated to.
	NeedsNewerNook bool `json:"needsNewerNook,omitempty"`
}

// Image is a picture in the catalog repo, published next to index.json and pinned by its hash. Servers
// fetch it only through the helper, which checks the hash, so the dashboard shows it from its own origin.
type Image struct {
	Path   string `json:"path"` // relative to the catalog's base URL: images/<app>/<file>.png
	SHA256 string `json:"sha256"`
	Alt    string `json:"alt,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

const (
	MaxImageBytes  = 1 << 20
	MaxScreenshots = 6
)

var imagePathRE = regexp.MustCompile(`^images/[a-z0-9-]+/[A-Za-z0-9_-][A-Za-z0-9._-]{0,63}\.(png|jpe?g)$`)

func (i Image) check() error {
	if !imagePathRE.MatchString(i.Path) || !sha256RE.MatchString(i.SHA256) || len(i.Alt) > 300 || i.Width < 0 || i.Height < 0 {
		return fmt.Errorf("bad image %q", i.Path)
	}
	return nil
}

type Catalog struct {
	Generated string             `json:"generated"`
	Apps      []CatalogApp       `json:"apps"`
	Repos     map[string]AptRepo `json:"repos,omitempty"` // third-party apt repositories the catalog's apt apps name
	FetchedAt string             `json:"fetchedAt,omitempty"`
	ReadBy    string             `json:"readBy,omitempty"` // the nook version that read this copy
}

// checkListing checks what the store shows about an app.
func (a CatalogApp) checkListing() error {
	if !catalogIDRE.MatchString(a.ID) || a.Name == "" || a.Version == "" || len(a.Version) > 40 {
		return fmt.Errorf("catalog entry %q: bad id, name or version", a.ID)
	}
	if a.Nook != "" && !nookVersionRE.MatchString(a.Nook) {
		return fmt.Errorf("catalog entry %s: nook is a version like 1.64.0, not %q", a.ID, a.Nook)
	}
	if a.Repo != "" && !strings.HasPrefix(a.Repo, "https://") {
		return fmt.Errorf("catalog entry %s: repo must be an https URL", a.ID)
	}
	if a.Icon != nil {
		if err := a.Icon.check(); err != nil {
			return fmt.Errorf("catalog entry %s: %v", a.ID, err)
		}
	}
	if len(a.Screenshots) > MaxScreenshots {
		return fmt.Errorf("catalog entry %s: at most %d screenshots", a.ID, MaxScreenshots)
	}
	for _, i := range a.Screenshots {
		if err := i.check(); err != nil {
			return fmt.Errorf("catalog entry %s: %v", a.ID, err)
		}
	}
	return nil
}

func (a CatalogApp) check() error {
	if err := a.checkListing(); err != nil {
		return err
	}
	if a.Apt != nil {
		if err := a.checkApt(); err != nil {
			return err
		}
	} else if !fileNameRE.MatchString(a.Binary) {
		return fmt.Errorf("catalog entry %s: bad binary name", a.ID)
	}
	if len(a.ServerPackages) > 20 {
		return fmt.Errorf("catalog entry %s: up to 20 server packages", a.ID)
	}
	for _, p := range a.ServerPackages {
		if !aptPkgRE.MatchString(p) {
			return fmt.Errorf("catalog entry %s: bad server package %q", a.ID, p)
		}
	}
	for name, body := range a.Files {
		if !fileNameRE.MatchString(name) || (a.Binary != "" && name == a.Binary) || name == "nook.json" || len(body) > 64<<10 {
			return fmt.Errorf("catalog entry %s: bad file %q", a.ID, name)
		}
	}
	for arch, art := range a.Artifacts {
		test, isTest := update.TestServer() // UPDATE_API (root-set, for tests) may serve plain http
		okURL := strings.HasPrefix(art.URL, "https://") || (isTest && strings.HasPrefix(art.URL, test))
		if !okURL || !sha256RE.MatchString(art.SHA256) || !artifactFormats[art.Format] {
			return fmt.Errorf("catalog entry %s/%s: bad artifact", a.ID, arch)
		}
	}
	if a.Site != "" && !names.Site(a.Site) {
		return fmt.Errorf("catalog entry %s: bad site", a.ID)
	}
	if a.Auth != "" && (a.Auth != "nook-token" && a.Auth != "nook-login" || a.kind() != "web") {
		return fmt.Errorf(`catalog entry %s: auth can only be "nook-token" or "nook-login", on a web app`, a.ID)
	}
	if a.GRPC && a.kind() != "web" {
		return fmt.Errorf("catalog entry %s: grpc is for a web app", a.ID)
	}
	if a.OwnTokens && a.Auth == "" {
		return fmt.Errorf("catalog entry %s: ownTokens goes with auth", a.ID)
	}
	if a.Tokens != nil {
		if a.Auth == "" {
			return fmt.Errorf("catalog entry %s: tokens goes with auth", a.ID)
		}
		if err := a.Tokens.check(); err != nil {
			return fmt.Errorf("catalog entry %s: %v", a.ID, err)
		}
	}
	if len(a.Open) > 0 && a.Auth == "" || len(a.Open) > 20 {
		return fmt.Errorf("catalog entry %s: open needs auth, and at most 20 paths", a.ID)
	}
	if a.Listen != "" && a.Listen != "any" {
		return fmt.Errorf(`catalog entry %s: listen can only be "any"`, a.ID)
	}
	for _, o := range a.Open {
		if !openPathRE.MatchString(o) {
			return fmt.Errorf("catalog entry %s: bad open path %q", a.ID, o)
		}
	}
	switch a.Kind {
	case "", "web", "service", "cron":
	case "runtime":
		if _, ok := a.Files["run"]; ok || a.Health != "" || a.Schedule != "" {
			return fmt.Errorf("catalog entry %s: a runtime is files other apps run: no run file, health or schedule", a.ID)
		}
	default:
		return fmt.Errorf("catalog entry %s: bad kind", a.ID)
	}
	if len(a.Ports) > 0 && a.kind() != "web" && a.kind() != "service" || len(a.Ports) > 10 {
		return fmt.Errorf("catalog entry %s: up to 10 ports, on a web app or service", a.ID)
	}
	for _, p := range a.Ports {
		if err := checkPublicPort(p, 0, -1); err != nil {
			return fmt.Errorf("catalog entry %s: %v", a.ID, err)
		}
	}
	for _, f := range a.Env {
		if !envNameRE.MatchString(f.Key) || names.ReservedEnv[f.Key] {
			return fmt.Errorf("catalog entry %s: bad env %q", a.ID, f.Key)
		}
	}
	if err := a.checkDocs(); err != nil {
		return err
	}
	if a.Backup != nil {
		if err := a.Backup.check(); err != nil {
			return fmt.Errorf("catalog entry %s: %v", a.ID, err)
		}
	}
	m := Manifest{Kind: a.kind(), Needs: a.Needs, Provides: a.Provides}
	return checkServices(&m)
}

// CheckCatalogApp validates an entry the way servers will (used by the catalog builder).
func CheckCatalogApp(a CatalogApp) error { return a.check() }

func (a CatalogApp) kind() string {
	if a.Kind == "" {
		return "web"
	}
	return a.Kind
}

func (a CatalogApp) site() string {
	if a.Site != "" {
		return a.Site
	}
	return a.ID
}

func findCatalogApp(catalog, id string) (CatalogApp, error) {
	src, ok := catalogSource(catalog)
	if !ok {
		return CatalogApp{}, fmt.Errorf("the catalog it came from (%s) was removed", catalog)
	}
	c, err := loadFrom(src, false)
	if c == nil {
		return CatalogApp{}, err
	}
	for _, a := range c.Apps {
		if a.ID == id {
			return a, nil
		}
	}
	return CatalogApp{}, fmt.Errorf("%q isn't in the %s catalog", id, src.Name)
}

// ---- installed apps ----

// catalogRepos is a catalog's apt repositories.
func catalogRepos(catalog string) map[string]AptRepo {
	src, ok := catalogSource(catalog)
	if !ok {
		return nil
	}
	c, _ := loadFrom(src, false)
	if c == nil {
		return nil
	}
	return c.Repos
}
