package core

// A server's own DNS through Cloudflare: with "Add records for this server's names" on, every name this server serves that doesn't
// resolve here gets an A (or AAAA) record pointing here, DNS only, when a saved Cloudflare token can see its zone.
// A record already there for another address is never replaced: that name stays where it points, and the Domains
// page says so. Names a wildcard record already brings here are left alone, so a server with its own wildcard
// (*.nook2.example.com) adds records only for names outside it.

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sparkstonepdx/nook/internal/caddyfile"
	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/rpc"
)

// OwnDNSView is what the Domains page shows: whether it's on, and each name's state.
type OwnDNSView struct {
	On    bool         `json:"on"`
	Names []OwnDNSName `json:"names"`
}

// OwnDNSName is one name's state: added, already here, or why not.
type OwnDNSName struct {
	Name   string `json:"name"`
	State  string `json:"state"` // here, added, elsewhere, nozone, error
	Detail string `json:"detail,omitempty"`
	At     int64  `json:"at"`
}

type ownDNSState struct {
	Names map[string]OwnDNSName `json:"names"`
}

var (
	ownDNSMu   sync.Mutex
	ownDNSFile = func() string { return filepath.Join(config.StateDir, "own-dns.json") }
	// lookupIP and ownDNSHosts are vars for tests.
	lookupIP    = net.LookupIP
	ownDNSHosts = func() []string {
		var out []string
		for _, text := range otherCaddyFiles("") {
			live, red := caddyfile.Hosts(text)
			out = append(out, live...)
			out = append(out, red...)
		}
		if d := config.LoadDashboard().Host; d != "" {
			out = append(out, d)
		}
		return out
	}
	// how long a name's state stands before it's looked at again
	ownDNSAgain = map[string]time.Duration{"here": 24 * time.Hour, "added": 24 * time.Hour, "elsewhere": 6 * time.Hour, "nozone": 6 * time.Hour, "error": 30 * time.Minute}
)

// OwnDNSOn says whether this server adds its own records (vars for tests, with its IP).
var (
	OwnDNSOn = func() bool { return config.Read(config.ConfigFile)["OWN_DNS"] == "on" }
	ownDNSIP = func() string { return config.Load().SSHHost }
)

// SetOwnDNS turns adding this server's own records on or off, and on, adds them now.
func (h *Host) SetOwnDNS(on bool) error {
	if on {
		if ip := net.ParseIP(ownDNSIP()); ip == nil {
			return fmt.Errorf("this server's IP address isn't known (SSH_HOST in %s): records have to point at one", config.ConfigFile)
		}
		if !HasCloudflareToken() {
			return fmt.Errorf("no Cloudflare token is saved here: set up a wildcard certificate with Cloudflare first (Domains → Certificates); that token adds these records too")
		}
	}
	config.Set(config.ConfigFile, "OWN_DNS", map[bool]string{true: "on", false: "off"}[on])
	if on {
		ownDNSMu.Lock()
		os.Remove(ownDNSFile()) // look at every name again
		ownDNSMu.Unlock()
		h.OwnDNS()
	}
	return nil
}

// OwnDNSStatus is what's been done for each name, for the Domains page.
func OwnDNSStatus() []OwnDNSName {
	st := loadOwnDNS()
	out := make([]OwnDNSName, 0, len(st.Names))
	for _, n := range st.Names {
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b OwnDNSName) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// OwnDNS adds the records this server's names are missing, once per name (looked at again after a while).
func (h *Host) OwnDNS() {
	if !OwnDNSOn() {
		return
	}
	ip := net.ParseIP(ownDNSIP())
	if ip == nil {
		return
	}
	ownDNSMu.Lock()
	defer ownDNSMu.Unlock()
	st := loadOwnDNS()
	now := time.Now()
	seen := map[string]bool{}
	changed := false
	for _, name := range ownDNSHosts() {
		name = strings.ToLower(strings.TrimSuffix(name, "."))
		if seen[name] || strings.Contains(name, "*") || net.ParseIP(name) != nil || !strings.Contains(name, ".") {
			continue
		}
		seen[name] = true
		if old, ok := st.Names[name]; ok && now.Sub(time.Unix(old.At, 0)) < ownDNSAgain[old.State] {
			continue
		}
		n := OwnDNSName{Name: name, At: now.Unix()}
		switch {
		case resolvesTo(name, ip):
			n.State = "here"
		case !CloudflareSees(name):
			n.State, n.Detail = "nozone", "no saved Cloudflare token can see its zone"
		default:
			if err := h.PointAt(name, ip.String()); err != nil {
				n.State, n.Detail = "error", err.Error()
				if strings.Contains(err.Error(), "already has") {
					n.State = "elsewhere"
				}
			} else {
				n.State = "added"
			}
		}
		st.Names[name] = n
		changed = true
	}
	for name := range st.Names { // names this server no longer serves
		if !seen[name] {
			delete(st.Names, name)
			changed = true
		}
	}
	if changed {
		b, _ := json.MarshalIndent(st, "", "  ")
		config.WriteAtomic(ownDNSFile(), b, 0o600)
	}
}

var (
	ownDNSKick = make(chan struct{}, 1)
	inHelper   bool // this process is the helper, which runs the watcher
	// helperKick wakes the helper's watcher from another process (nook-admin); a var for tests.
	helperKick = func() {
		rpc.Call(config.HelperSocket, rpc.Request{Op: "ownDNSKick", By: "nook-admin"}, 5*time.Second)
	}
)

// KickOwnDNS has the watcher look at this server's names now: after a deploy or any change to Caddy's sites,
// or the dashboard's address. From nook-admin, it tells the helper (best effort: a kick the helper missed is
// made up when it next starts, since it looks at every name then).
func KickOwnDNS() {
	if !inHelper {
		if OwnDNSOn() {
			helperKick()
		}
		return
	}
	select {
	case ownDNSKick <- struct{}{}:
	default:
	}
}

// nextOwnDNSRetry is when the earliest name that failed (a Cloudflare error) is due another try, if any. Names in
// any other state wait for the next change to this server's names.
func nextOwnDNSRetry(st ownDNSState, now time.Time) (time.Duration, bool) {
	var next time.Duration
	found := false
	for _, n := range st.Names {
		if n.State != "error" {
			continue
		}
		d := time.Unix(n.At, 0).Add(ownDNSAgain["error"]).Sub(now)
		if !found || d < next {
			next, found = max(d, time.Second), true
		}
	}
	return next, found
}

// WatchOwnDNS adds records when this server's names change, and retries a name that failed when its retry is
// due. It doesn't poll: a record changed somewhere else is looked at again on the next change here.
func WatchOwnDNS() {
	h := New(log.Writer())
	for {
		h.OwnDNS()
		var retry <-chan time.Time
		if d, ok := nextOwnDNSRetry(loadOwnDNS(), time.Now()); ok {
			retry = time.After(d)
		}
		select {
		case <-ownDNSKick:
			time.Sleep(2 * time.Second) // a sync of every app kicks once per app: take them together
			select {
			case <-ownDNSKick:
			default:
			}
		case <-retry: // nil, and never ready, when nothing failed
		}
	}
}

func resolvesTo(name string, ip net.IP) bool {
	ips, err := lookupIP(name)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(ips, ip.Equal)
}

func loadOwnDNS() ownDNSState {
	st := ownDNSState{Names: map[string]OwnDNSName{}}
	if b, err := os.ReadFile(ownDNSFile()); err == nil {
		json.Unmarshal(b, &st)
	}
	if st.Names == nil {
		st.Names = map[string]OwnDNSName{}
	}
	return st
}
