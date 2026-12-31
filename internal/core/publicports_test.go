package core

import (
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
)

func tcpPorts(numbers ...int) []PublicPort {
	var out []PublicPort
	for _, number := range numbers {
		out = append(out, PublicPort{Number: number})
	}
	return out
}

var stunPort = PublicPort{Number: 3478, UDP: true}

func TestPublicPortChecks(t *testing.T) {
	for _, p := range append(tcpPorts(0, 22, 80, 443, 2019, 20005, 70000), PublicPort{53, true}, PublicPort{443, true}, PublicPort{20005, true}) {
		if checkPublicPort(p, 20000, 29999) == nil {
			t.Errorf("granted %s", p)
		}
	}
	for _, p := range append(tcpPorts(25, 465, 587, 993, 30001), stunPort) {
		if err := checkPublicPort(p, 20000, 29999); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if ps, err := ParsePorts("25,465 3478/udp"); err != nil || !slices.Equal(ps, append(tcpPorts(25, 465), stunPort)) {
		t.Fatal(ps, err)
	}
	for _, bad := range []string{"25,smtp", "/udp", "3478/tcp", "3478/udp/udp"} {
		if _, err := ParsePorts(bad); err == nil {
			t.Errorf("parsed %q", bad)
		}
	}
}

func TestPublicPortJSON(t *testing.T) {
	const text = `[25,"3478/udp"]`
	var ports []PublicPort
	if err := json.Unmarshal([]byte(text), &ports); err != nil || !slices.Equal(ports, []PublicPort{{Number: 25}, stunPort}) {
		t.Fatal(ports, err)
	}
	if b, err := json.Marshal(ports); err != nil || string(b) != text {
		t.Fatalf("%s %v", b, err)
	}
	for _, bad := range []string{`["smtp"]`, `[true]`, `[2.5]`} {
		if json.Unmarshal([]byte(bad), &ports) == nil {
			t.Errorf("read %s", bad)
		}
	}
}

func TestOpenPorts(t *testing.T) {
	old := grantedPorts
	defer func() { grantedPorts = old }()
	grantedPorts = func(string) []PublicPort { return append(tcpPorts(25, 993), stunPort) }
	h := &Host{Out: io.Discard}
	taken, missing := map[PublicPort]string{}, map[PublicPort]bool{}
	if got := h.openPorts("mail", "mail", append(tcpPorts(993, 25, 587, 3478), stunPort), taken, missing); !slices.Equal(got, append(tcpPorts(25, 993), stunPort)) {
		t.Fatalf("only asked and granted: %v", got)
	}
	if !missing[PublicPort{Number: 587}] || !missing[PublicPort{Number: 3478}] || len(missing) != 2 {
		t.Fatalf("587 and 3478 over TCP are asked for and not granted: %v", missing)
	}
	if got := h.openPorts("mail", "other", tcpPorts(25), taken, missing); len(got) != 0 {
		t.Fatalf("two sites can't both have 25: %v", got)
	}
}

func TestPublicPortUnitLines(t *testing.T) {
	base := sandbox("/srv/nook/mail", "mail", bindRules(20001, false, 20000, 29999), false)
	if withPublicPorts(base, nil) != base {
		t.Fatal("no ports, no change")
	}
	low := withPublicPorts(base, tcpPorts(25, 993))
	for _, want := range []string{"SocketBindAllow=tcp:25\nSocketBindAllow=tcp:993\nSocketBindDeny=any\n", "AmbientCapabilities=CAP_NET_BIND_SERVICE\nCapabilityBoundingSet=CAP_NET_BIND_SERVICE\n"} {
		if !strings.Contains(low, want) {
			t.Fatalf("missing %q in\n%s", want, low)
		}
	}
	if strings.Contains(low, "CapabilityBoundingSet=\n") {
		t.Fatal("still drops every capability")
	}
	if udp := withPublicPorts(base, []PublicPort{stunPort}); !strings.Contains(udp, "SocketBindAllow=udp:3478\nSocketBindDeny=any\n") || strings.Contains(udp, "tcp:3478") {
		t.Fatalf("only UDP is allowed:\n%s", udp)
	}
	high := withPublicPorts(base, tcpPorts(30001))
	if strings.Contains(high, "CAP_NET_BIND_SERVICE") || !strings.Contains(high, "CapabilityBoundingSet=\n") {
		t.Fatal("a port over 1024 needs no capability")
	}
	if strings.Index(low, "SocketBindAllow=tcp:20001") > strings.Index(low, "SocketBindDeny=any") {
		t.Fatal("allows go before the deny")
	}
}

func TestPublicPortsWithStrictSandbox(t *testing.T) {
	s := withPublicPorts(sandbox("/srv/nook/mail", "mail", bindRules(20001, false, 20000, 29999), true), tcpPorts(25))
	if !strings.Contains(s, "CapabilityBoundingSet=CAP_NET_BIND_SERVICE") || !strings.Contains(s, "SystemCallFilter=@system-service") {
		t.Fatalf("both apply:\n%s", s)
	}
}
