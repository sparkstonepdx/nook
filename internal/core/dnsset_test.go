package core

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/grants"
)

func TestSetDNS(t *testing.T) {
	dir := t.TempDir()
	certsFile, dnsEnvFile = filepath.Join(dir, "certs.json"), filepath.Join(dir, "dns.env")
	os.WriteFile(certsFile, []byte(`{"wildcards":[{"domain":"client.com","provider":"cloudflare","env":"NOOK_DNS_1"}]}`), 0o600)
	os.WriteFile(dnsEnvFile, []byte("NOOK_DNS_1=cf-token\n"), 0o600)
	oldH, oldR, oldCF, oldG := dnsHooks, runDNSHook, cfDo, loadGrants
	t.Cleanup(func() { dnsHooks, runDNSHook, cfDo, loadGrants = oldH, oldR, oldCF, oldG })
	loadGrants = func() grants.List {
		return grants.Parse("stalwart port-domain client.com 25,993\nstalwart host mail.client.com\n")
	}
	dnsHooks = func(string) map[string]string { return map[string]string{"mail": "./dns.sh"} }
	runDNSHook = func(app, site, run string, domains, hosts []string) (string, error) {
		return "MX client.com 10 mail.client.com.\nTXT client.com v=spf1 mx -all\nTXT _dmarc.client.com v=DMARC1; p=quarantine\nTXT s1._domainkey.client.com v=DKIM1; k=rsa; p=ABC\n", nil
	}
	// the zone as it is: Google's MX, an old SPF, a site verification TXT, the DMARC already right
	zone := map[string][]map[string]any{
		"MX client.com":                {{"id": "mx1", "type": "MX", "priority": float64(1), "content": "aspmx.l.google.com"}, {"id": "mx2", "type": "MX", "priority": float64(5), "content": "alt1.aspmx.l.google.com"}},
		"TXT client.com":               {{"id": "t1", "type": "TXT", "content": `"v=spf1 include:_spf.google.com ~all"`}, {"id": "t2", "type": "TXT", "content": "google-site-verification=xyz"}},
		"TXT _dmarc.client.com":        {{"id": "d1", "type": "TXT", "content": "v=DMARC1; p=quarantine"}},
		"TXT s1._domainkey.client.com": nil,
	}
	var calls []string
	cfDo = func(token, method, path string, body any) (map[string]any, error) {
		if token != "cf-token" {
			return nil, fmt.Errorf("wrong token")
		}
		calls = append(calls, method+" "+path)
		switch {
		case strings.HasPrefix(path, "/zones?name="):
			if strings.HasSuffix(path, "=client.com") {
				return map[string]any{"result": []any{map[string]any{"id": "Z1"}}}, nil
			}
			return map[string]any{"result": []any{}}, nil
		case method == "GET":
			q := path[strings.Index(path, "type="):]
			typ := strings.TrimPrefix(strings.Split(q, "&")[0], "type=")
			name := strings.TrimPrefix(strings.Split(q, "&")[1], "name=")
			var res []any
			for _, r := range zone[typ+" "+name] {
				res = append(res, r)
			}
			return map[string]any{"result": res}, nil
		}
		return map[string]any{"success": true}, nil
	}
	plan, err := PlanDNS("stalwart", "client.com")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]DNSChange{}
	for _, c := range plan.Changes {
		got[c.Type+" "+c.Name+" "+txtKind(c.Value)] = c
	}
	if c := got["MX client.com "]; c.Action != "replace" || len(c.Old) != 2 || c.Old[0] != "1 aspmx.l.google.com" {
		t.Fatalf("MX: %+v", c)
	}
	if c := got["TXT client.com v=spf1"]; c.Action != "replace" || len(c.Old) != 1 || !strings.Contains(c.Old[0], "_spf.google.com") {
		t.Fatalf("SPF replaces only the old SPF, not the verification: %+v", c)
	}
	if got["TXT _dmarc.client.com v=DMARC1"].Action != "ok" || got["TXT s1._domainkey.client.com v=DKIM1"].Action != "add" {
		t.Fatalf("%+v", plan.Changes)
	}
	calls = nil
	if err := New(&strings.Builder{}).SetDNS("stalwart", "client.com", plan.Version); err != nil {
		t.Fatal(err)
	}
	var writes []string
	for _, c := range calls {
		if !strings.HasPrefix(c, "GET") {
			writes = append(writes, c)
		}
	}
	if len(writes) != 1 || writes[0] != "POST /zones/Z1/dns_records/batch" {
		t.Fatalf("writes:\n%s", strings.Join(writes, "\n"))
	}
	if r, _ := cfRecord("SRV", "_submissions._tcp.client.com", "0 1 465 mail.client.com."); r["data"].(map[string]any)["port"] != 465 {
		t.Fatalf("SRV: %v", r)
	}
	if _, err := PlanDNS("other", "client.com"); err == nil {
		t.Fatal("an app without a port grant there got a plan")
	}
}

func TestPointAt(t *testing.T) {
	dir := t.TempDir()
	oldC, oldE, oldCF := certsFile, dnsEnvFile, cfDo
	t.Cleanup(func() { certsFile, dnsEnvFile, cfDo = oldC, oldE, oldCF })
	certsFile, dnsEnvFile = filepath.Join(dir, "certs.json"), filepath.Join(dir, "dns.env")
	os.WriteFile(certsFile, []byte(`{"wildcards":[{"domain":"example.com","provider":"cloudflare","env":"NOOK_DNS_1"}]}`), 0o600)
	os.WriteFile(dnsEnvFile, []byte("NOOK_DNS_1=cf-token\n"), 0o600)
	records := map[string][]any{
		"taken.admin.example.com": {map[string]any{"type": "A", "content": "198.51.100.9"}},
		"same.admin.example.com":  {map[string]any{"type": "A", "content": "203.0.113.7"}},
	}
	var posted []map[string]any
	cfDo = func(token, method, path string, body any) (map[string]any, error) {
		switch {
		case strings.HasPrefix(path, "/zones?name="):
			if strings.HasSuffix(path, "=example.com") {
				return map[string]any{"result": []any{map[string]any{"id": "Z1"}}}, nil
			}
			return map[string]any{"result": []any{}}, nil
		case method == "GET":
			name := path[strings.Index(path, "name=")+5:]
			return map[string]any{"result": records[name]}, nil
		case method == "POST":
			posted = append(posted, body.(map[string]any))
			return map[string]any{"success": true}, nil
		}
		return nil, fmt.Errorf("unexpected %s %s", method, path)
	}
	h := New(io.Discard)
	if !CloudflareSees("server-2.admin.example.com") || CloudflareSees("other.org") {
		t.Fatal("which names Cloudflare sees")
	}
	if err := h.PointAt("server-2.admin.example.com", "203.0.113.7"); err != nil {
		t.Fatal(err)
	}
	if len(posted) != 1 || posted[0]["type"] != "A" || posted[0]["proxied"] != false || posted[0]["content"] != "203.0.113.7" {
		t.Fatalf("posted %+v", posted)
	}
	if err := h.PointAt("same.admin.example.com", "203.0.113.7"); err != nil || len(posted) != 1 {
		t.Fatalf("already right: %v, posted %d", err, len(posted))
	}
	if err := h.PointAt("taken.admin.example.com", "203.0.113.7"); err == nil || !strings.Contains(err.Error(), "already has") {
		t.Fatalf("taken: %v", err)
	}
	if err := h.PointAt("v6.admin.example.com", "2001:db8::7"); err != nil || posted[1]["type"] != "AAAA" {
		t.Fatalf("v6: %v %+v", err, posted)
	}
}

// fakeZone stands in for client.com at Cloudflare: its records, and whether it takes new ones.
type fakeZone struct {
	records []map[string]any
	refuses bool
	unheard bool // the change is made, but its answer is lost
}

func (z *fakeZone) do(_, method, path string, body any) (map[string]any, error) {
	switch {
	case strings.HasPrefix(path, "/zones?name="):
		return map[string]any{"result": []any{map[string]any{"id": "Z1"}}}, nil
	case method == "GET":
		query, _ := url.ParseQuery(path[strings.Index(path, "?")+1:])
		found := []any{}
		for _, r := range z.records {
			if r["type"] == query.Get("type") && r["name"] == query.Get("name") {
				found = append(found, r)
			}
		}
		return map[string]any{"result": found}, nil
	case method == "DELETE":
		z.remove(path[strings.LastIndex(path, "/")+1:])
	case z.refuses:
		return map[string]any{"success": false}, errors.New("Cloudflare: Content for MX record is invalid")
	case strings.HasSuffix(path, "/batch"):
		batch := body.(map[string]any)
		for _, r := range batch["deletes"].([]map[string]any) {
			z.remove(r["id"].(string))
		}
		z.records = append(z.records, batch["posts"].([]map[string]any)...)
	default:
		z.records = append(z.records, body.(map[string]any))
	}
	if z.unheard {
		return nil, errors.New("couldn't reach Cloudflare: timeout")
	}
	return map[string]any{"success": true}, nil
}

func (z *fakeZone) remove(id string) {
	z.records = slices.DeleteFunc(z.records, func(r map[string]any) bool { return r["id"] == id })
}

func (z *fakeZone) mail() string {
	var shown []string
	for _, r := range z.records {
		shown = append(shown, cfShown(r))
	}
	slices.Sort(shown)
	return strings.Join(shown, ", ")
}

func mxRecord(id string, priority float64, host string) map[string]any {
	return map[string]any{"id": id, "type": "MX", "name": "client.com", "priority": priority, "content": host}
}

// mailZone is client.com with its mail elsewhere, and an app that wants it at the hosts in wanted.
func mailZone(t *testing.T, wanted string) *fakeZone {
	t.Helper()
	dir := t.TempDir()
	oldCerts, oldEnv, oldHooks, oldRun, oldCF, oldGrants := certsFile, dnsEnvFile, dnsHooks, runDNSHook, cfDo, loadGrants
	t.Cleanup(func() {
		certsFile, dnsEnvFile, dnsHooks, runDNSHook, cfDo, loadGrants = oldCerts, oldEnv, oldHooks, oldRun, oldCF, oldGrants
	})
	certsFile, dnsEnvFile = filepath.Join(dir, "certs.json"), filepath.Join(dir, "dns.env")
	os.WriteFile(certsFile, []byte(`{"wildcards":[{"domain":"client.com","provider":"cloudflare","env":"NOOK_DNS_1"}]}`), 0o600)
	os.WriteFile(dnsEnvFile, []byte("NOOK_DNS_1=cf-token\n"), 0o600)
	loadGrants = func() grants.List { return grants.Parse("mail port-domain client.com 25\n") }
	dnsHooks = func(string) map[string]string { return map[string]string{"mail": "./dns.sh"} }
	runDNSHook = func(string, string, string, []string, []string) (string, error) { return wanted, nil }
	zone := &fakeZone{records: []map[string]any{mxRecord("old-1", 1, "mx.oldmail.example"), mxRecord("old-2", 5, "mx2.oldmail.example")}}
	cfDo = zone.do
	return zone
}

const oldMail = "1 mx.oldmail.example, 5 mx2.oldmail.example"

func planVersion(t *testing.T) string {
	t.Helper()
	plan, err := PlanDNS("mail", "client.com")
	if err != nil {
		t.Fatal(err)
	}
	return plan.Version
}

func setMailDNS(shown string) error {
	return New(io.Discard).SetDNS("mail", "client.com", shown)
}

func TestSetDNSKeepsOldRecordsWhenNewOnesAreRefused(t *testing.T) {
	zone := mailZone(t, "MX client.com 10 mail.client.com.\n")
	zone.refuses = true
	err := setMailDNS(planVersion(t))
	if err == nil || !strings.Contains(err.Error(), "are as they were") {
		t.Fatalf("it should say nothing changed: %v", err)
	}
	if zone.mail() != oldMail {
		t.Fatalf("the domain's mail records are now %q", zone.mail())
	}
}

func TestSetDNSSaysWhenTheAnswerIsLost(t *testing.T) {
	zone := mailZone(t, "MX client.com 10 mail.client.com.\n")
	version := planVersion(t)
	zone.unheard = true
	if err := setMailDNS(version); err == nil || !strings.Contains(err.Error(), "may or may not") {
		t.Fatalf("%v", err)
	}
}

func TestSetDNSOnlyReplacesWhatWasShown(t *testing.T) {
	zone := mailZone(t, "MX client.com 10 mail.client.com.\n")
	shown := planVersion(t)
	zone.records = append(zone.records, mxRecord("backup", 20, "backup.oldmail.example"))
	withBackup := zone.mail()
	if err := setMailDNS(shown); err == nil || !strings.Contains(err.Error(), "different now") {
		t.Fatalf("a record added since: %v", err)
	}
	if err := setMailDNS(""); err == nil || !strings.Contains(err.Error(), "MX client.com 1 mx.oldmail.example") {
		t.Fatalf("a plan nobody saw should name what it would replace: %v", err)
	}
	if zone.mail() != withBackup {
		t.Fatalf("records changed anyway: %q", zone.mail())
	}
	if err := setMailDNS(planVersion(t)); err != nil {
		t.Fatal(err)
	}
	if zone.mail() != "10 mail.client.com" {
		t.Fatalf("records: %q", zone.mail())
	}
	if err := setMailDNS(""); err != nil {
		t.Fatalf("nothing to replace needs no plan: %v", err)
	}
}

func TestPlanDNSKeepsTheAppsOtherRecords(t *testing.T) {
	zone := mailZone(t, "MX client.com 10 mail.client.com.\nMX client.com 20 mail2.client.com.\n")
	zone.records = []map[string]any{mxRecord("first", 10, "mail.client.com")}
	if err := setMailDNS(planVersion(t)); err != nil {
		t.Fatal(err)
	}
	if zone.mail() != "10 mail.client.com, 20 mail2.client.com" {
		t.Fatalf("adding the second MX left %q", zone.mail())
	}
}

func TestPlanVersionIgnoresTheOrderOfRecords(t *testing.T) {
	zone := mailZone(t, "MX client.com 10 mail.client.com.\n")
	version := planVersion(t)
	slices.Reverse(zone.records)
	if planVersion(t) != version {
		t.Fatal("the same records in another order made another plan")
	}
}
