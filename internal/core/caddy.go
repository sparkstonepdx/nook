package core

// Caddy itself: its version, validating its config with the DNS tokens loaded, and replacing it with a build
// from caddyserver.com that has the DNS plugins.

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/update"
)

func caddyEnv(tokens map[string]string) []string {
	env := os.Environ()
	if os.Getenv("HOME") == "" {
		env = append(env, "HOME=/root")
	}
	for k, v := range tokens {
		env = append(env, k+"="+v)
	}
	return env
}

// caddyValidate checks the whole Caddyfile the way Caddy will load it, tokens included.
func caddyValidate() (string, error) {
	cmd := exec.Command("caddy", "validate", "--config", config.Caddyfile, "--adapter", "caddyfile")
	cmd.Env = caddyEnv(readDNSEnv())
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// ---- generated config ----

type CaddyInfo struct {
	Version        string          `json:"version"`
	PreferWildcard bool            `json:"preferWildcard"` // 2.10+: uses a managed wildcard for its subdomains by itself
	Held           bool            `json:"held"`           // apt-mark hold, so an apt upgrade can't drop plugins
	Modules        map[string]bool `json:"modules"`        // provider id -> its DNS module is built in
}

var caddyVersionRE = regexp.MustCompile(`v?(\d+)\.(\d+)\.(\d+)`)

func caddyAtLeast(version string, major, minor int) bool {
	m := caddyVersionRE.FindStringSubmatch(version)
	if m == nil {
		return false
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	return a > major || a == major && b >= minor
}

// hasLine says whether a command's output has a line that's just word (trailing space aside), as caddy
// list-modules and apt-mark showhold print them.
func hasLine(out []byte, word string) bool {
	for _, l := range strings.Split(string(out), "\n") {
		if strings.TrimRight(l, " \t\r") == word {
			return true
		}
	}
	return false
}

func caddyInfo() CaddyInfo {
	info := CaddyInfo{Modules: map[string]bool{}}
	if out, err := exec.Command("caddy", "version").Output(); err == nil {
		info.Version = strings.Fields(strings.TrimSpace(string(out)) + " ")[0]
	}
	info.PreferWildcard = caddyAtLeast(info.Version, 2, 10)
	mods, _ := exec.Command("caddy", "list-modules").Output()
	for _, p := range dnsProviders {
		info.Modules[p.ID] = hasLine(mods, p.Module)
	}
	held, _ := exec.Command("apt-mark", "showhold").Output()
	info.Held = hasLine(held, "caddy")
	return info
}

// ---- own certificates until the wildcard is issued ----

// Caddy 2.10+ uses a managed wildcard for every subdomain it covers and stops getting them certificates of their
// own, so until the wildcard is issued (a rate limit can hold it for days) those hosts would serve nothing. Hosts
// under a wildcard that isn't issued yet keep their own certificate (`tls force_automate`), and the helper switches
// them over once it is. The dashboard address always keeps its own, so a wildcard can't lock anyone out.

var caddyVersionCache struct {
	mtime   time.Time
	version string
}

// caddyVersion is the installed Caddy's version, read again only when the binary changes.
var caddyVersion = func() string {
	bin, err := exec.LookPath("caddy")
	if err != nil {
		return ""
	}
	st, err := os.Stat(bin)
	if err != nil {
		return ""
	}
	if !st.ModTime().Equal(caddyVersionCache.mtime) {
		out, _ := exec.Command(bin, "version").Output()
		caddyVersionCache.mtime, caddyVersionCache.version = st.ModTime(), strings.TrimSpace(string(out))
	}
	return caddyVersionCache.version
}

// caddyForceAutomate: whether this Caddy prefers wildcards (and so understands force_automate), 2.10+.
func caddyForceAutomate() bool { return caddyAtLeast(caddyVersion(), 2, 10) }

// streamCloseDelay is how long live websockets outlast a reload on Caddy 2.7+ (older ones reject the setting and
// close them at once). When it runs out Caddy closes them whatever the state, and clients reconnect through the
// new config. A day, so a deploy never drops a long-lived sync connection; the cost is that a connection opened
// before an access change (login turned on, a site removed) can last up to a day after it.
func streamCloseDelay() string {
	if caddyAtLeast(caddyVersion(), 2, 7) {
		return "24h"
	}
	return ""
}

// wildcardIssued: Caddy has a current certificate for *.domain in its store.

// Caddy with plugins comes from Caddy's build server (what `caddy add-package` uses), not from apt: Debian's caddy
// has no add-package or upgrade, and its version is often older than 2.10, which uses a wildcard for subdomains. The binary is
// replaced in place (the distro's unit and config stay), keeps its port permission, and the package is held so
// an apt upgrade can't put a plugin-less Caddy back.
var caddyDownload = "https://caddyserver.com/api/download"

// caddyPlugins is every DNS plugin the running Caddy has, plus extra: a rebuild must keep them all.
func caddyPlugins(extra string) []string {
	info := caddyInfo()
	var pkgs []string
	for _, p := range dnsProviders {
		if info.Modules[p.ID] || p.ID == extra {
			pkgs = append(pkgs, p.Package)
		}
	}
	return pkgs
}

// AddDNSPlugin gets a Caddy with provider's DNS module (and every plugin it already has), and holds the package.
func (h *Host) AddDNSPlugin(provider string) error {
	p, ok := dnsProvider(provider)
	if !ok {
		return fmt.Errorf("unknown DNS provider %q", provider)
	}
	if caddyInfo().Modules[p.ID] {
		h.say("Caddy already has the %s plugin", p.Name)
		return h.holdCaddy()
	}
	if err := h.installCaddyBuild(caddyPlugins(p.ID), p.Module, ""); err != nil {
		return err
	}
	return h.holdCaddy()
}

// UpgradeCaddy gets the current Caddy with the same plugins, and goes back to this one if that doesn't work.
func (h *Host) UpgradeCaddy() error {
	err := h.upgradeCaddy()
	noteCaddyUpdate(err)
	return err
}

func (h *Host) upgradeCaddy() error {
	before, answeredBefore := caddyInfo(), caddyAnswers()
	var want string
	for _, p := range dnsProviders {
		if before.Modules[p.ID] {
			want = p.Module
		}
	}
	if err := h.installCaddyBuild(caddyPlugins(""), want, before.Version); err != nil {
		return err
	}
	cf, _ := os.ReadFile(config.Caddyfile)
	if clean := withoutPreferWildcard(string(cf)); clean != string(cf) {
		config.WriteAtomic(config.Caddyfile, []byte(clean), 0o644)
	}
	return h.startNewCaddy(answeredBefore)
}

func (h *Host) holdCaddy() error {
	if out, err := Run("apt-mark", "hold", "caddy"); err != nil {
		h.say("couldn't hold the caddy package: %s", strings.TrimSpace(out))
	} else {
		h.say("held the caddy package: apt won't replace it. nook lists newer versions with the system updates")
	}
	return h.restartCaddyIfValid()
}

// installCaddyBuild downloads Caddy with pkgs for this machine, checks it runs and has module, and swaps it in for
// the caddy on PATH. With newerThan, a build that isn't newer changes nothing and is an error. The old binary is kept
// beside it as caddy.nook-old.
func (h *Host) installCaddyBuild(pkgs []string, module, newerThan string) error {
	bin, err := caddyBinary()
	if err != nil {
		return err
	}
	q := url.Values{"os": {"linux"}, "arch": {runtime.GOARCH}}
	for _, p := range pkgs {
		q.Add("p", p)
	}
	h.say("downloading Caddy with %s from caddyserver.com (about 40 MB; takes a minute)", strings.Join(pkgs, ", "))
	resp, err := caddyHTTP.Get(caddyDownload + "?" + q.Encode())
	if err != nil {
		return fmt.Errorf("couldn't reach caddyserver.com: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
		return fmt.Errorf("caddyserver.com couldn't build it (%s): %s", resp.Status, strings.TrimSpace(string(b)))
	}
	tmp, err := os.CreateTemp(filepath.Dir(bin), ".caddy-nook-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, io.LimitReader(resp.Body, 300<<20)); err != nil {
		tmp.Close()
		return fmt.Errorf("download failed: %v", err)
	}
	tmp.Close()
	os.Chmod(tmp.Name(), 0o755)
	ver, err := exec.Command(tmp.Name(), "version").Output()
	if err != nil {
		return fmt.Errorf("the downloaded Caddy doesn't run: %v", err)
	}
	version := strings.Fields(string(ver) + " ?")[0]
	if newerThan != "" && !update.Newer(version, newerThan) {
		return fmt.Errorf("%w than %s (it sent %s); nothing changed", errNoNewerCaddy, newerThan, version)
	}
	if module != "" {
		mods, _ := exec.Command(tmp.Name(), "list-modules").Output()
		if !hasLine(mods, module) {
			return fmt.Errorf("the downloaded Caddy doesn't list %s", module)
		}
	}
	// keep the old binary's capabilities (binding ports 80 and 443 as the caddy user)
	if caps, err := exec.Command("getcap", bin).Output(); err == nil {
		if f := strings.Fields(string(caps)); len(f) >= 2 {
			if out, err := Run("setcap", strings.Join(f[1:], " "), tmp.Name()); err != nil {
				return fmt.Errorf("couldn't give the new Caddy the old one's capabilities: %s", strings.TrimSpace(out))
			}
		}
	}
	// check the config with the new binary before it's in place
	cmd := exec.Command(tmp.Name(), "validate", "--config", config.Caddyfile, "--adapter", "caddyfile")
	cmd.Env = caddyEnv(readDNSEnv())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("the new Caddy doesn't accept the current config; kept the old one\n%s", lastLines(string(out), 6))
	}
	if err := keepOldCaddy(bin); err != nil {
		return fmt.Errorf("couldn't keep the old Caddy, so nothing changed: %v", err)
	}
	if err := os.Rename(tmp.Name(), bin); err != nil {
		return err
	}
	h.say("installed Caddy %s (the previous one is kept as %s.nook-old)", version, bin)
	if streamCloseDelay() != "" { // 2.7+: rewrite the apps' blocks so live websockets outlast reloads
		New(io.Discard).SyncAll()
	}
	return nil
}

var caddyHTTP = &http.Client{Timeout: 10 * time.Minute}

const oldCaddySuffix = ".nook-old"

// keepOldCaddy gives the binary a second name, so it keeps its port permission too when the new one takes its place.
func keepOldCaddy(bin string) error {
	if err := os.Remove(bin + oldCaddySuffix); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Link(bin, bin+oldCaddySuffix)
}

func (h *Host) restartCaddyIfValid() error {
	if out, err := caddyValidate(); err != nil {
		return fmt.Errorf("Caddy's config doesn't validate, so it wasn't restarted:\n%s", lastLines(out, 6))
	}
	return h.restartCaddyNow()
}

func (h *Host) restartCaddyNow() error {
	unlock, err := Lock()
	if err != nil {
		return err
	}
	defer unlock()
	return h.makeCaddyLoad(restartCaddy)
}

// ---- token checks ----
