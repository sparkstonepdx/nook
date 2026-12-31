package core

// This server's own two names: the default domain (apps' sites are under it) and the dashboard's address. Changing
// one takes several steps, and any of them can fail or be cut short by a restart, so how far a change got is kept
// in server-names.json. A change that didn't finish can be asked for again, and the helper picks up one that was
// cut short when it starts.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/grants"
	"github.com/sparkstonepdx/nook/internal/names"
)

var serverNamesFile = filepath.Join(config.LibDir, "server-names.json") // a var for tests

const (
	defaultDomainName = "default-domain"
	dashboardName     = "dashboard"
)

type nameState string

const (
	nameUnknown nameState = ""        // from before nook kept this: it may have stopped half way
	nameSettled nameState = "settled" // everything uses the name
	nameMoving  nameState = "moving"
	nameStuck   nameState = "stuck" // a step failed
)

type nameEventName string

const (
	nameAsked   nameEventName = "asked"
	nameRefused nameEventName = "refused" // the web server didn't take it: the name before it stands
	nameFailed  nameEventName = "failed"
	nameDone    nameEventName = "done"
)

// serverName is how far a name's last change got.
type serverName struct {
	State   nameState `json:"state"`
	Name    string    `json:"name"`
	Leaving []string  `json:"leaving,omitempty"` // moving, stuck: the names something may still use
	Why     string    `json:"why,omitempty"`     // stuck: what went wrong
}

type nameEvent struct {
	name    nameEventName
	to      string // the name the change is to
	current string // asked, refused: the name in nook's settings before the change
	why     string // refused, failed
}

// next is the record after event. The end of a change that a newer one took over from is ignored.
func (record serverName) next(event nameEvent) serverName {
	if event.name == nameAsked {
		leaving := record.Leaving
		if event.current != "" && !slices.Contains(leaving, event.current) {
			leaving = append(slices.Clone(leaving), event.current)
		}
		leaving = slices.DeleteFunc(slices.Clone(leaving), func(name string) bool { return name == event.to })
		return serverName{State: nameMoving, Name: event.to, Leaving: leaving}
	}
	if record.State != nameMoving || record.Name != event.to {
		return record
	}
	switch event.name {
	case nameRefused:
		stillLeaving := slices.DeleteFunc(slices.Clone(record.Leaving), func(name string) bool { return name == event.current })
		if event.current != event.to && len(stillLeaving) == 0 {
			return serverName{State: nameSettled, Name: event.current}
		}
		return serverName{State: nameStuck, Name: event.current, Leaving: stillLeaving, Why: event.why} // it was stuck there before
	case nameFailed:
		return serverName{State: nameStuck, Name: record.Name, Leaving: record.Leaving, Why: event.why}
	default:
		return serverName{State: nameSettled, Name: record.Name}
	}
}

func readServerNames() map[string]serverName {
	all := map[string]serverName{}
	if content, err := os.ReadFile(serverNamesFile); err == nil {
		json.Unmarshal(content, &all)
	}
	return all
}

// serverNameOf is the record for which, when it's about the name in nook's settings now. Otherwise the change never
// got as far as the settings, or they were edited by hand.
func serverNameOf(which, current string) serverName {
	if record := readServerNames()[which]; record.Name == current {
		return record
	}
	return serverName{Name: current}
}

// moveServerName applies event and saves the record. Call it holding nook's lock.
func moveServerName(which string, event nameEvent) (serverName, error) {
	all := readServerNames()
	if all == nil {
		all = map[string]serverName{}
	}
	all[which] = all[which].next(event)
	content, _ := json.MarshalIndent(all, "", "  ")
	return all[which], config.WriteAtomic(serverNamesFile, content, 0o600)
}

// finishServerName records how a change to which ended, and returns its error, or that a newer change took over.
func finishServerName(which string, event nameEvent, failure error) error {
	unlock, err := Lock()
	if err != nil {
		return err
	}
	defer unlock()
	record, err := moveServerName(which, event)
	switch {
	case failure != nil:
		return failure
	case err != nil:
		return err
	case record.Name != event.to:
		return fmt.Errorf("it was changed again, to %s, before this finished", record.Name)
	}
	return nil
}

func under(domains []string) string {
	if len(domains) == 0 {
		return ""
	}
	return " under " + strings.Join(domains, " or ")
}

// startDefaultDomain saves d as the default domain, with the grants on the domains it replaces, and returns those.
func startDefaultDomain(d string) (leaving []string, err error) {
	unlock, err := Lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	record, err := moveServerName(defaultDomainName, nameEvent{name: nameAsked, to: d, current: config.Load().BaseDomain})
	if err != nil {
		return nil, err
	}
	if err := config.Set(config.ConfigFile, "BASE_DOMAIN", d); err != nil {
		return nil, err
	}
	gl, _ := grants.Load(config.GrantsFile)
	for i, g := range gl {
		if g.Kind == "sub" && slices.Contains(record.Leaving, g.Name) {
			gl[i].Name = d
		}
	}
	return record.Leaving, config.WriteAtomic(config.GrantsFile, []byte(gl.Text()), 0o600)
}

// movePreviews gives the open previews of sites on the default domain their address under the new one. Their folders
// are named by their whole address, unlike the sites themselves.
func (h *Host) movePreviews(leaving []string, domain string) error {
	unlock, err := Lock()
	if err != nil {
		return err
	}
	defer unlock()
	for _, app := range Apps() {
		sites := SiteNames(app)
		for _, site := range sites {
			for _, old := range leaving {
				base, number, isPreview := names.PreviewOf(site, old)
				if !isPreview || site != names.Preview(base, number, old) || strings.Contains(base, ".") {
					continue
				}
				if slices.Contains(sites, names.HostOf(base, old)) && !slices.Contains(sites, base) {
					continue // of a site that's named by its whole address, which keeps that address
				}
				if err := movePreview(app, site, names.Preview(base, number, domain)); err != nil {
					return fmt.Errorf("moving the preview %s: %v", site, err)
				}
			}
		}
	}
	return nil
}

const commandOutputBytes = 64 << 10

// movePreview renames a preview, with its settings. One deployed at the new address since then is newer, so it stays.
func movePreview(app, from, to string) error {
	u, err := LookupApp(app)
	if err != nil {
		return err
	}
	if u.hasSite(to) {
		if out, err := u.asAppIn(nil, commandOutputBytes, "site", "rm", from); err != nil {
			return errors.New(cmp.Or(strings.TrimSpace(string(out)), err.Error()))
		}
		return nil
	}
	if !names.Site(to) {
		return fmt.Errorf("the name %s is too long", to)
	}
	for _, kind := range []string{"deploy", "site"} { // before the folder: it's what says that there's still a preview to move
		err := os.Rename(Scope{kind, from}.path(app), Scope{kind, to}.path(app))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	sites, err := openDirNoFollow(filepath.Join(u.Home, "sites"))
	if err != nil {
		return err
	}
	defer sites.close()
	return sites.rename(from, to)
}

// startDashboardHost saves host as the dashboard's address, and returns the one it replaces.
func startDashboardHost(host string) (before string, err error) {
	unlock, err := Lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	before = config.LoadDashboard().Host
	if _, err := moveServerName(dashboardName, nameEvent{name: nameAsked, to: host, current: before}); err != nil {
		return "", err
	}
	return before, config.Set(config.DashboardEnv, "DASHBOARD_HOST", host)
}

// refuseDashboardHost puts back the address the web server still has, and returns why it didn't take host.
func refuseDashboardHost(before, host string, why error) error {
	unlock, err := Lock()
	if err != nil {
		return why
	}
	refusal := nameEvent{name: nameRefused, to: host, current: before, why: why.Error()}
	if config.LoadDashboard().Host == host { // not changed again meanwhile
		if err := config.Set(config.DashboardEnv, "DASHBOARD_HOST", before); err != nil {
			refusal.name = nameFailed
		}
	}
	unlock()
	return finishServerName(dashboardName, refusal, why)
}

func (record serverName) unfinished() bool {
	return record.State == nameMoving || record.State == nameStuck
}

// resumeServerNames finishes a change that the helper was stopped in the middle of, or that failed.
func resumeServerNames(h *Host) {
	if domain := serverNameOf(defaultDomainName, config.Load().BaseDomain); domain.unfinished() {
		if err := h.SetDefaultDomain(domain.Name); err != nil {
			log.Printf("finishing the change of default domain: %v", err)
		}
	}
	if dashboard := serverNameOf(dashboardName, config.LoadDashboard().Host); dashboard.unfinished() {
		if err := h.SetDashboardHost(dashboard.Name); err != nil {
			log.Printf("finishing the change of the dashboard's address: %v", err)
		}
	}
}
