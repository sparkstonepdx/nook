package core

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOwnDNS(t *testing.T) {
	dir := t.TempDir()
	oldC, oldE, oldCF, oldF, oldL, oldH, oldOn, oldIP := certsFile, dnsEnvFile, cfDo, ownDNSFile, lookupIP, ownDNSHosts, OwnDNSOn, ownDNSIP
	t.Cleanup(func() {
		certsFile, dnsEnvFile, cfDo, ownDNSFile, lookupIP, ownDNSHosts, OwnDNSOn, ownDNSIP = oldC, oldE, oldCF, oldF, oldL, oldH, oldOn, oldIP
	})
	certsFile, dnsEnvFile = filepath.Join(dir, "certs.json"), filepath.Join(dir, "dns.env")
	os.WriteFile(certsFile, []byte(`{"wildcards":[{"domain":"nook2.example.com","provider":"cloudflare","env":"NOOK_DNS_1"}]}`), 0o600)
	os.WriteFile(dnsEnvFile, []byte("NOOK_DNS_1=cf-token\n"), 0o600)
	ownDNSFile = func() string { return filepath.Join(dir, "own-dns.json") }
	ownDNSIP = func() string { return "203.0.113.7" }
	on := false
	OwnDNSOn = func() bool { return on }
	hosts := []string{"nook2.example.com", "blog.nook2.example.com", "shop.example.com", "taken.example.com", "app.other.org", "*.nook2.example.com"}
	ownDNSHosts = func() []string { return hosts }
	// the wildcard brings blog.nook2 here; shop and taken are under example.com, which the token sees
	lookups := 0
	lookupIP = func(name string) ([]net.IP, error) {
		lookups++
		switch name {
		case "nook2.example.com", "blog.nook2.example.com":
			return []net.IP{net.ParseIP("203.0.113.7")}, nil
		case "taken.example.com":
			return []net.IP{net.ParseIP("198.51.100.9")}, nil
		}
		return nil, fmt.Errorf("no such host")
	}
	var posted []string
	cfDo = func(token, method, path string, body any) (map[string]any, error) {
		switch {
		case strings.HasPrefix(path, "/zones?name="):
			if strings.HasSuffix(path, "=example.com") {
				return map[string]any{"result": []any{map[string]any{"id": "Z1"}}}, nil
			}
			return map[string]any{"result": []any{}}, nil
		case method == "GET" && strings.HasSuffix(path, "name=taken.example.com"):
			return map[string]any{"result": []any{map[string]any{"type": "A", "content": "198.51.100.9"}}}, nil
		case method == "GET":
			return map[string]any{"result": []any{}}, nil
		case method == "POST":
			posted = append(posted, fmt.Sprint(body.(map[string]any)["name"]))
			return map[string]any{"success": true}, nil
		}
		return nil, fmt.Errorf("unexpected %s %s", method, path)
	}
	h := New(io.Discard)
	h.OwnDNS()
	if len(posted) != 0 || len(OwnDNSStatus()) != 0 {
		t.Fatal("added records while off")
	}
	on = true
	h.OwnDNS()
	if strings.Join(posted, " ") != "shop.example.com" {
		t.Fatalf("posted %v", posted)
	}
	want := map[string]string{"nook2.example.com": "here", "blog.nook2.example.com": "here", "shop.example.com": "added", "taken.example.com": "elsewhere", "app.other.org": "nozone"}
	got := OwnDNSStatus()
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for _, n := range got {
		if want[n.Name] != n.State {
			t.Fatalf("%s: %s (%s)", n.Name, n.State, n.Detail)
		}
	}
	// nothing new: nothing looked up again
	lookups, posted = 0, nil
	h.OwnDNS()
	if lookups != 0 || len(posted) != 0 {
		t.Fatalf("looked again: %d lookups, %v", lookups, posted)
	}
	// a new name gets its record; one no longer served is forgotten
	hosts = []string{"nook2.example.com", "api.example.com"}
	h.OwnDNS()
	if strings.Join(posted, " ") != "api.example.com" || len(OwnDNSStatus()) != 2 {
		t.Fatalf("posted %v, status %+v", posted, OwnDNSStatus())
	}
}

// From nook-admin, a change to Caddy's sites wakes the helper's watcher; in the helper, the kick is a signal.
func TestKickOwnDNS(t *testing.T) {
	oldOn, oldKick, oldIn := OwnDNSOn, helperKick, inHelper
	t.Cleanup(func() { OwnDNSOn, helperKick, inHelper = oldOn, oldKick, oldIn })
	kicked := 0
	helperKick = func() { kicked++ }
	on := false
	OwnDNSOn = func() bool { return on }
	inHelper = false
	KickOwnDNS()
	on = true
	KickOwnDNS()
	if kicked != 1 {
		t.Fatalf("told the helper %d times", kicked)
	}
	inHelper = true
	KickOwnDNS()
	KickOwnDNS() // a second kick before the watcher wakes is the same kick
	if kicked != 1 || len(ownDNSKick) != 1 {
		t.Fatalf("kicked %d, queued %d", kicked, len(ownDNSKick))
	}
	<-ownDNSKick
}

// Only a name that failed gets a retry timer; everything else waits for the next change.
func TestOwnDNSRetry(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	st := ownDNSState{Names: map[string]OwnDNSName{
		"a.example.com": {Name: "a.example.com", State: "here", At: now.Unix()},
		"b.example.com": {Name: "b.example.com", State: "elsewhere", At: now.Unix()},
	}}
	if _, ok := nextOwnDNSRetry(st, now); ok {
		t.Fatal("a retry with nothing failed")
	}
	st.Names["c.example.com"] = OwnDNSName{Name: "c.example.com", State: "error", At: now.Add(-10 * time.Minute).Unix()}
	st.Names["d.example.com"] = OwnDNSName{Name: "d.example.com", State: "error", At: now.Add(-40 * time.Minute).Unix()}
	if d, ok := nextOwnDNSRetry(st, now); !ok || d != time.Second {
		t.Fatalf("overdue: %v %v", d, ok)
	}
	delete(st.Names, "d.example.com")
	if d, ok := nextOwnDNSRetry(st, now); !ok || d != 20*time.Minute {
		t.Fatalf("due in 20 minutes: %v %v", d, ok)
	}
}
