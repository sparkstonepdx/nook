package core

import (
	"net"
	"strings"

	"github.com/sparkstonepdx/nook/internal/grants"
)

// GrantThroughCloudflare does for a newly allowed domain what a Cloudflare token saved here can: a wildcard
// certificate for a domain or its subdomains (with that token, once the Caddy plugin is in), and A records
// pointing here for the names the grant covers (the domain and *.domain, *.domain, the hostname), DNS only and
// never replacing a record that's already there. Nothing here fails the grant: what it can't do, it says.
func (h *Host) GrantThroughCloudflare(g grants.Grant) {
	name := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(g.Name)), "*.")
	tok, _, zone, err := cfZone(name)
	if err != nil {
		h.say("Cloudflare: no saved token can see %s's zone, so its certificate and records are left to you", name)
		return
	}
	h.say("Cloudflare: %s is in the zone %s", name, zone)

	if g.Kind == "domain" || g.Kind == "sub" {
		if _, has := loadCerts().find(name); has {
			h.say("*.%s already has a wildcard certificate", name)
		} else if !caddyInfo().Modules["cloudflare"] {
			h.say("not getting a wildcard for *.%s: Caddy doesn't have the Cloudflare plugin (Domains → Certificates adds it)", name)
		} else if err := h.SetWildcard(name, "cloudflare", tok); err != nil {
			h.say("couldn't set up a wildcard for *.%s: %v", name, err)
		}
	}

	var names []string
	switch g.Kind {
	case "domain":
		names = []string{name, "*." + name}
	case "sub":
		names = []string{"*." + name}
	case "host", "port-host":
		names = []string{name}
	default: // port-domain: the app's records (MX and so on) are Set DNS's, since they can replace what's there
		return
	}
	ip := ownDNSIP()
	if net.ParseIP(ip) == nil {
		h.say("not adding records: this server's IP address isn't known (SSH_HOST)")
		return
	}
	for _, n := range names {
		if err := h.PointAt(n, ip); err != nil {
			h.say("left %s alone: %v", n, err)
		}
	}
}
