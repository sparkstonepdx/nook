package core

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/grants"
)

func TestGrantThroughCloudflare(t *testing.T) {
	dir := t.TempDir()
	certsFile, dnsEnvFile = filepath.Join(dir, "certs.json"), filepath.Join(dir, "dns.env")
	os.WriteFile(certsFile, []byte(`{"wildcards":[{"domain":"client.com","provider":"cloudflare","env":"NOOK_DNS_1"}]}`), 0o600)
	os.WriteFile(dnsEnvFile, []byte("NOOK_DNS_1=cf-token\n"), 0o600)
	oldCF, oldIP := cfDo, ownDNSIP
	t.Cleanup(func() { cfDo, ownDNSIP = oldCF, oldIP })
	ownDNSIP = func() string { return "203.0.113.7" }
	// in the zone: client.com points somewhere else already; *.client.com has nothing
	var added []string
	cfDo = func(token, method, path string, body any) (map[string]any, error) {
		switch {
		case strings.HasPrefix(path, "/zones?name="):
			if strings.HasSuffix(path, "=client.com") {
				return map[string]any{"result": []any{map[string]any{"id": "Z1"}}}, nil
			}
			return map[string]any{"result": []any{}}, nil
		case method == "GET" && strings.HasSuffix(path, "name=client.com"):
			return map[string]any{"result": []any{map[string]any{"type": "A", "content": "198.51.100.1"}}}, nil
		case method == "GET":
			return map[string]any{"result": []any{}}, nil
		case method == "POST":
			r := body.(map[string]any)
			added = append(added, r["type"].(string)+" "+r["name"].(string)+" "+r["content"].(string))
		}
		return map[string]any{"success": true}, nil
	}

	var out bytes.Buffer
	h := &Host{Out: &out}
	h.GrantThroughCloudflare(grants.Grant{App: "shop", Kind: "domain", Name: "client.com"})
	if !slices.Equal(added, []string{"A *.client.com 203.0.113.7"}) {
		t.Fatalf("added %v\n%s", added, out.String())
	}
	for _, want := range []string{"already has a wildcard", "left client.com alone", "already has an A record (198.51.100.1)"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output doesn't say %q:\n%s", want, out.String())
		}
	}

	// a hostname gets only its own record; a domain no token can see is left alone, without failing
	added, out = nil, bytes.Buffer{}
	h.GrantThroughCloudflare(grants.Grant{App: "shop", Kind: "host", Name: "shop.client.com"})
	if !slices.Equal(added, []string{"A shop.client.com 203.0.113.7"}) {
		t.Fatalf("host: added %v", added)
	}
	added, out = nil, bytes.Buffer{}
	h.GrantThroughCloudflare(grants.Grant{App: "shop", Kind: "domain", Name: "other.org"})
	if len(added) > 0 || !strings.Contains(out.String(), "no saved token can see other.org") {
		t.Fatalf("other zone: added %v\n%s", added, out.String())
	}
}
