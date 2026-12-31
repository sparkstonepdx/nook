package core

// What Caddy has loaded, as opposed to what nook wrote. A reload can fail, or nook can stop between writing and
// reloading, so the files alone don't say what's being served. CaddyLoaded holds the config of the last load that
// worked and which run of Caddy it was. Everything here needs the lock.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/sparkstonepdx/nook/internal/caddyfile"
	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/publishing"
)

type caddyLoad struct {
	Run    string `json:"run"`              // systemd's id for this run of Caddy: a restart gets a new one
	Config string `json:"config,omitempty"` // digest of every config file; empty when not known
}

func readCaddyLoad() caddyLoad {
	var load caddyLoad
	if content, err := os.ReadFile(config.CaddyLoaded); err == nil {
		json.Unmarshal(content, &load)
	}
	return load
}

func writeCaddyLoad(load caddyLoad) {
	content, _ := json.Marshal(load)
	config.WriteAtomic(config.CaddyLoaded, content, 0o600)
}

func caddyRun() string { return UnitProps("caddy.service", "InvocationID")["InvocationID"] }

// caddyConfigDigest covers the Caddyfile and every file nook has it import.
func caddyConfigDigest() string {
	files, _ := filepath.Glob(filepath.Join(config.CaddyDir, "*.caddy"))
	apps, _ := filepath.Glob(filepath.Join(config.CaddyAppsDir, "*.caddy"))
	digest := sha256.New()
	for _, path := range append(append([]string{config.Caddyfile}, files...), apps...) {
		content, _ := os.ReadFile(path)
		fmt.Fprintf(digest, "%s %s\n", path, configDigest(string(content)))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// configDigest leaves out the lines that change with every deploy without changing Caddy's config.
func configDigest(text string) string {
	sum := sha256.Sum256([]byte(caddyfile.WithoutSiteLines(text)))
	return hex.EncodeToString(sum[:])
}

func appConfig(app string) string {
	content, _ := os.ReadFile(filepath.Join(config.CaddyAppsDir, app+".caddy"))
	return string(content)
}

// noticeCaddyRestart handles Caddy having started since the last load: it read the files then, so what was waiting
// for a load has had one. Runs before anything is written. The config still counts as not known, so the next load
// happens even when nothing changed.
func (h *Host) noticeCaddyRestart() {
	load, run := readCaddyLoad(), caddyRun()
	if run == "" || load.Run == run {
		return
	}
	if load.Run != "" {
		h.recordLoad(nil)
	}
	writeCaddyLoad(caddyLoad{Run: run})
}

const reloadCaddy, restartCaddy = "reload", "restart"

// slowReload is when a reload is worth a line in the deploy history: every other change waits for it.
const slowReload = 5 * time.Second

// loadCaddy gets Caddy to load what's on disk, unless it has it already.
func (h *Host) loadCaddy() error {
	if load := readCaddyLoad(); load.Run != "" && load == (caddyLoad{Run: caddyRun(), Config: caddyConfigDigest()}) {
		h.recordLoad(nil)
		return nil
	}
	return h.makeCaddyLoad(reloadCaddy)
}

// tryNow is the button that syncs everything again, whichever app someone came from.
const tryNow = "To try again now, open Server on the dashboard and press Check now"

const caddyDidNotLoad = "the web server didn't load the change, so it isn't live. nook tries again with the next change. " + tryNow

func (h *Host) makeCaddyLoad(how string) error {
	run, digest, started := caddyRun(), caddyConfigDigest(), time.Now()
	out, err := Run("systemctl", how, "caddy")
	took := time.Since(started)
	if err != nil {
		h.say("the web server didn't load the change after %s: %s", took.Round(time.Second), lastLines(out, 3))
		h.recordLoad(errors.New(caddyDidNotLoad))
		return errors.New(caddyDidNotLoad)
	}
	if took > slowReload {
		h.say("the web server took %s to load the change", took.Round(time.Second))
	}
	if how == restartCaddy {
		run = caddyRun()
	}
	writeCaddyLoad(caddyLoad{Run: run, Config: digest})
	h.recordLoad(nil)
	return nil
}

// recordLoad tells every app's sites how a load went. When it failed, an app whose own config Caddy has already is
// live all the same.
func (h *Host) recordLoad(failure error) {
	for _, app := range publishing.Apps() {
		u, err := LookupApp(app)
		if err != nil {
			continue
		}
		record, _ := publishing.Read(app)
		var notLiveYet []string
		for site, status := range record.Sites {
			if status.State != publishing.Live {
				notLiveYet = append(notLiveYet, site)
			}
		}
		text := appConfig(app)
		digest := configDigest(text)
		if failure != nil && record.Loaded != digest {
			record.MoveAll(publishing.Event{Name: publishing.CaddyFailed, Why: failure.Error()})
		} else {
			record.Loaded = digest
			record.Serving, _ = caddyfile.Hosts(text)
			record.MoveAll(publishing.Event{Name: publishing.CaddyLoaded})
		}
		if err := publishing.Write(app, u.GID, record); err != nil {
			h.say("%s: couldn't note what's live: %v", app, err)
		}
		for _, site := range notLiveYet {
			if record.Sites[site].State == publishing.Live {
				h.replaceLegacyPreview(u, site)
			}
		}
	}
}

// servedHosts are the addresses Caddy serves for app now. run is Caddy's current run: one that started since the
// last load read the files itself.
func servedHosts(app, run string) []string {
	record, known := publishing.Read(app)
	if !known || readCaddyLoad().Run != run {
		hosts, _ := caddyfile.Hosts(appConfig(app))
		return hosts
	}
	return record.Serving
}

// refusedOver are the apps with a site that was refused one of these addresses because it was taken.
func refusedOver(freed []string) []string {
	var apps []string
	for _, app := range publishing.Apps() {
		record, _ := publishing.Read(app)
		for _, status := range record.Sites {
			if status.State == publishing.Refused && slices.Contains(freed, status.Host) {
				apps = append(apps, app)
				break
			}
		}
	}
	sort.Strings(apps)
	return apps
}

// hostsGone is every address in before that isn't in after.
func hostsGone(before, after string) []string {
	kept, _ := caddyfile.Hosts(after)
	had, _ := caddyfile.Hosts(before)
	return slices.DeleteFunc(had, func(host string) bool { return slices.Contains(kept, host) })
}
