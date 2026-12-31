package core

// Setting the records an app's port grant needs through Cloudflare (#95 step 2), with the token already saved for the domain's
// wildcard certificate (an "Edit zone DNS" token). The dashboard shows the plan first: what's already right, what's
// added, and what it replaces, since replacing an MX moves where the domain's mail goes.
//
// What it replaces, at the same name: every MX (a domain's mail goes to one place), a CNAME or SRV, and only the
// TXT record that starts the same way (v=spf1, v=DMARC1, v=DKIM1). Other TXT records, like a site verification,
// are left alone. A record the app wants is never one of them, even when it's beside one that's replaced.
//
// The whole plan goes to Cloudflare as one batch, which it does all of or none of, so a domain is never left between
// its old records and its new ones. And it's only done as it was shown: SetDNS takes the plan's Version, and changes
// nothing if the records have changed since.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/grants"
)

type DNSChange struct {
	Type   string   `json:"type"`
	Name   string   `json:"name"`
	Value  string   `json:"value"`
	Action string   `json:"action"` // ok, add, replace
	Old    []string `json:"old,omitempty"`
	oldIDs []string
}

type DNSPlan struct {
	Domain  string      `json:"domain"`
	App     string      `json:"app"`
	Zone    string      `json:"zone"`
	Version string      `json:"version"` // names these changes to these records: SetDNS does only the plan that was shown
	Changes []DNSChange `json:"changes"`
	zoneID  string
	token   string
}

func (plan DNSPlan) version() string {
	var lines []string
	for _, ch := range plan.Changes {
		lines = append(lines, fmt.Sprintf("%q", []string{ch.Action, ch.Type, ch.Name, ch.Value}))
		for i, id := range ch.oldIDs {
			lines = append(lines, fmt.Sprintf("%q", []string{"old", ch.Type, ch.Name, id, ch.Old[i]}))
		}
	}
	slices.Sort(lines) // neither the apps nor Cloudflare promise an order
	hash := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(hash[:])[:planVersionLength]
}

// replaced is every record the plan removes, as "MX client.com 1 aspmx.l.google.com".
func (plan DNSPlan) replaced() []string {
	var records []string
	for _, ch := range plan.Changes {
		for _, old := range ch.Old {
			if record := ch.Type + " " + ch.Name + " " + old; !slices.Contains(records, record) {
				records = append(records, record)
			}
		}
	}
	return records
}

const planVersionLength = 12

// cfDo is one Cloudflare API call; a var for tests.
var cfDo = func(token, method, path string, body any) (map[string]any, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, cloudflareAPI+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := certHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("couldn't reach Cloudflare: %v", err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("Cloudflare answered %s", resp.Status)
	}
	if out["success"] != true {
		return out, fmt.Errorf("Cloudflare: %s", cfErrors(out))
	}
	return out, nil
}

// cfZone finds the zone holding domain with one of the saved Cloudflare tokens.
func cfZone(domain string) (token, zoneID, zone string, err error) {
	env := readDNSEnv()
	tried := map[string]bool{}
	for _, w := range loadCerts().Wildcards {
		tok := env[w.Env]
		if w.Provider != "cloudflare" || tok == "" || tried[tok] {
			continue
		}
		tried[tok] = true
		labels := strings.Split(domain, ".")
		for i := 0; i+2 <= len(labels); i++ {
			name := strings.Join(labels[i:], ".")
			b, err := cfDo(tok, "GET", "/zones?name="+url.QueryEscape(name), nil)
			if err != nil {
				continue
			}
			if res, ok := b["result"].([]any); ok && len(res) > 0 {
				if z, ok := res[0].(map[string]any); ok {
					return tok, fmt.Sprint(z["id"]), name, nil
				}
			}
		}
	}
	return "", "", "", fmt.Errorf("no saved Cloudflare token can see %s. Set up a wildcard certificate for it with Cloudflare first (Domains → Certificates); that token sets these records too", domain)
}

// HasCloudflareToken says whether some saved token is for Cloudflare (the page offers to set records then).
func HasCloudflareToken() bool {
	env := readDNSEnv()
	for _, w := range loadCerts().Wildcards {
		if w.Provider == "cloudflare" && env[w.Env] != "" {
			return true
		}
	}
	return false
}

// cfRecord is what Cloudflare stores for a record: its content (and priority or SRV data).
func cfRecord(typ, name, value string) (map[string]any, error) {
	rec := map[string]any{"type": typ, "name": name, "ttl": 1}
	f := strings.Fields(value)
	switch typ {
	case "MX":
		if len(f) != 2 {
			return nil, fmt.Errorf("MX %s: want \"PRIORITY HOST\", not %q", name, value)
		}
		p, err := strconv.Atoi(f[0])
		if err != nil {
			return nil, fmt.Errorf("MX %s: %q isn't a priority", name, f[0])
		}
		rec["priority"], rec["content"] = p, strings.TrimSuffix(f[1], ".")
	case "SRV":
		if len(f) != 4 {
			return nil, fmt.Errorf("SRV %s: want \"PRIORITY WEIGHT PORT TARGET\", not %q", name, value)
		}
		var n [3]int
		for i := range n {
			v, err := strconv.Atoi(f[i])
			if err != nil {
				return nil, fmt.Errorf("SRV %s: %q isn't a number", name, f[i])
			}
			n[i] = v
		}
		rec["data"] = map[string]any{"priority": n[0], "weight": n[1], "port": n[2], "target": strings.TrimSuffix(f[3], ".")}
	case "CNAME":
		rec["content"] = strings.TrimSuffix(value, ".")
	default:
		rec["content"] = value
	}
	return rec, nil
}

// cfShown is an existing record as the plan shows it, in the same form the app prints.
func cfShown(r map[string]any) string {
	switch r["type"] {
	case "MX":
		return fmt.Sprintf("%v %v", num(r["priority"]), r["content"])
	case "SRV":
		if d, ok := r["data"].(map[string]any); ok {
			return fmt.Sprintf("%v %v %v %v", num(d["priority"]), num(d["weight"]), num(d["port"]), d["target"])
		}
	}
	return strings.Trim(fmt.Sprint(r["content"]), `"`)
}

func num(v any) string {
	if f, ok := v.(float64); ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

func sameRecord(want map[string]any, have map[string]any) bool {
	wantRec := map[string]any{"type": want["type"], "priority": want["priority"], "content": want["content"], "data": want["data"]}
	return cfShown(wantRec) == cfShown(have)
}

// txtKind is what a TXT record is, by how it starts: v=spf1, v=DMARC1, v=DKIM1, or "" for anything else.
func txtKind(v string) string {
	v = strings.Trim(strings.TrimSpace(v), `"`)
	for _, k := range []string{"v=spf1", "v=DMARC1", "v=DKIM1"} {
		if strings.HasPrefix(strings.ToLower(v), strings.ToLower(k)) {
			return k
		}
	}
	return ""
}

// loadGrants is a var for tests.
var loadGrants = func() grants.List {
	gl, _ := grants.Load(config.GrantsFile)
	return gl
}

// PlanDNS is what setting the records app's port grant on name needs would do, without changing anything.
func PlanDNS(app, name string) (DNSPlan, error) {
	var mine grants.List
	for _, g := range loadGrants().For(app) {
		if g.IsPorts() && g.Name == name {
			mine = append(mine, g)
		}
	}
	if len(mine) == 0 {
		return DNSPlan{}, fmt.Errorf("%s has no port grant for %s", app, name)
	}
	recs := appDNSRecords(mine)
	if len(recs) == 0 {
		return DNSPlan{}, fmt.Errorf("%s didn't say which records %s needs (its dns script printed none, or it isn't running)", app, name)
	}
	domain := name
	tok, zoneID, zone, err := cfZone(domain)
	if err != nil {
		return DNSPlan{}, err
	}
	plan := DNSPlan{Domain: domain, App: app, Zone: zone, zoneID: zoneID, token: tok}
	for _, r := range recs {
		want, err := cfRecord(r.Type, r.Name, r.Value)
		if err != nil {
			return plan, err
		}
		b, err := cfDo(tok, "GET", "/zones/"+zoneID+"/dns_records?per_page=100&type="+r.Type+"&name="+url.QueryEscape(r.Name), nil)
		if err != nil {
			return plan, err
		}
		ch := DNSChange{Type: r.Type, Name: r.Name, Value: r.Value, Action: "add"}
		existing, _ := b["result"].([]any)
		for _, e := range existing {
			have, ok := e.(map[string]any)
			if !ok {
				continue
			}
			if sameRecord(want, have) {
				ch.Action, ch.Old, ch.oldIDs = "ok", nil, nil
				break
			}
			if wantedElsewhere(recs, r, have) {
				continue
			}
			if r.Type != "TXT" || (txtKind(r.Value) != "" && txtKind(r.Value) == txtKind(fmt.Sprint(have["content"]))) {
				ch.Action = "replace"
				ch.Old = append(ch.Old, cfShown(have))
				ch.oldIDs = append(ch.oldIDs, fmt.Sprint(have["id"]))
			}
		}
		plan.Changes = append(plan.Changes, ch)
	}
	plan.Version = plan.version()
	return plan, nil
}

// wantedElsewhere says whether have is another of the records the app wants at the same name, like the second of two
// MX records.
func wantedElsewhere(wanted []DNSRecord, this DNSRecord, have map[string]any) bool {
	return slices.ContainsFunc(wanted, func(other DNSRecord) bool {
		if other.Type != this.Type || other.Name != this.Name {
			return false
		}
		rec, err := cfRecord(other.Type, other.Name, other.Value)
		return err == nil && sameRecord(rec, have)
	})
}

// SetDNS makes the changes of the plan whose Version is shown, all of them or none. With shown empty nobody has seen
// the plan, so it only goes ahead if it replaces nothing.
func (h *Host) SetDNS(app, domain, shown string) error {
	plan, err := PlanDNS(app, domain)
	if err != nil {
		return err
	}
	if replaced := plan.replaced(); shown == "" && len(replaced) > 0 {
		return fmt.Errorf("nothing was changed, because this would replace records you haven't been shown:\n  %s\nOpen Set up DNS on the Domains page to check them, or run nook-admin dns plan %s %s", strings.Join(replaced, "\n  "), app, domain)
	}
	if shown != "" && shown != plan.Version {
		return fmt.Errorf("nothing was changed, because %s's records are different now from the ones you were shown. Look at them again, then decide", domain)
	}
	deletes, posts, done := []map[string]any{}, []map[string]any{}, []string{}
	deleted := map[string]bool{}
	for _, ch := range plan.Changes {
		if ch.Action == "ok" {
			continue
		}
		for _, id := range ch.oldIDs {
			if !deleted[id] {
				deleted[id] = true
				deletes = append(deletes, map[string]any{"id": id})
			}
		}
		rec, err := cfRecord(ch.Type, ch.Name, ch.Value)
		if err != nil {
			return err
		}
		posts = append(posts, rec)
		done = append(done, fmt.Sprintf("%s %s %s %s", map[string]string{"add": "added", "replace": "replaced"}[ch.Action], ch.Type, ch.Name, ch.Value))
	}
	if len(posts) == 0 {
		h.say("%s's records were already right", domain)
		return nil
	}
	answer, err := cfDo(plan.token, "POST", "/zones/"+plan.zoneID+"/dns_records/batch", map[string]any{"deletes": deletes, "posts": posts})
	if err != nil && answer == nil {
		return fmt.Errorf("%v. The change may or may not have been made: look at %s's records again to see", err, domain)
	}
	if err != nil {
		return fmt.Errorf("Cloudflare refused the change, so %s's records are as they were. %v", domain, err)
	}
	for _, line := range done {
		h.say("%s", line)
	}
	return nil
}

// PointAt makes name an A (or AAAA) record for ip through Cloudflare, DNS only (not proxied, so the server there
// gets its own certificate): for a new server's dashboard address, as server-2.admin.example.com. A record already
// there for ip is left as it is; one pointing somewhere else, or a CNAME, is never replaced.
func (h *Host) PointAt(name, ip string) error {
	addr := net.ParseIP(ip)
	if addr == nil {
		return fmt.Errorf("%s isn't an IP address: the record has to point at one", ip)
	}
	typ := "A"
	if addr.To4() == nil {
		typ = "AAAA"
	}
	tok, zoneID, _, err := cfZone(name)
	if err != nil {
		return err
	}
	b, err := cfDo(tok, "GET", "/zones/"+zoneID+"/dns_records?per_page=100&name="+url.QueryEscape(name), nil)
	if err != nil {
		return err
	}
	existing, _ := b["result"].([]any)
	for _, e := range existing {
		r, _ := e.(map[string]any)
		switch t, c := fmt.Sprint(r["type"]), fmt.Sprint(r["content"]); {
		case t == typ && net.ParseIP(c).Equal(addr):
			h.say("%s already points at %s", name, ip)
			return nil
		case t == "A" || t == "AAAA" || t == "CNAME":
			a := map[bool]string{true: "an", false: "a"}[t != "CNAME"]
			return fmt.Errorf("%s already has %s %s record (%s): pick another name, or change it in Cloudflare", name, a, t, c)
		}
	}
	rec := map[string]any{"type": typ, "name": name, "content": addr.String(), "ttl": 1, "proxied": false}
	if _, err := cfDo(tok, "POST", "/zones/"+zoneID+"/dns_records", rec); err != nil {
		return fmt.Errorf("adding %s %s: %v", typ, name, err)
	}
	h.say("added %s %s %s (Cloudflare, DNS only)", typ, name, ip)
	return nil
}

// CloudflareSees says whether a saved Cloudflare token can set records for name.
func CloudflareSees(name string) bool {
	if name == "" || !HasCloudflareToken() {
		return false
	}
	_, _, _, err := cfZone(name)
	return err == nil
}
