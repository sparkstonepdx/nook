package core

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const udpSuffix = "/udp"

// PublicPort is one of the server's own ports: 993 over TCP, or 3478/udp. The same number over the other protocol
// is a different port. In JSON a TCP port is a number, as it was before UDP, and a UDP one a string ("3478/udp").
type PublicPort struct {
	Number int
	UDP    bool
}

func (p PublicPort) String() string {
	if p.UDP {
		return strconv.Itoa(p.Number) + udpSuffix
	}
	return strconv.Itoa(p.Number)
}

func (p PublicPort) protocol() string {
	if p.UDP {
		return "udp"
	}
	return "tcp"
}

func parsePublicPort(s string) (PublicPort, error) {
	digits, udp := strings.CutSuffix(s, udpSuffix)
	number, err := strconv.Atoi(digits)
	if err != nil {
		return PublicPort{}, fmt.Errorf("%q isn't a port, like 993 or 3478/udp", s)
	}
	return PublicPort{Number: number, UDP: udp}, nil
}

func (p PublicPort) MarshalJSON() ([]byte, error) {
	if p.UDP {
		return json.Marshal(p.String())
	}
	return json.Marshal(p.Number)
}

func (p *PublicPort) UnmarshalJSON(b []byte) error {
	if json.Unmarshal(b, &p.Number) == nil {
		p.UDP = false
		return nil
	}
	var text string
	if err := json.Unmarshal(b, &text); err != nil {
		return fmt.Errorf("%s isn't a port, like 993 or \"3478/udp\"", b)
	}
	parsed, err := parsePublicPort(text)
	*p = parsed
	return err
}

func comparePublicPorts(a, b PublicPort) int {
	return cmp.Or(cmp.Compare(a.Number, b.Number), cmp.Compare(a.protocol(), b.protocol()))
}

func sortedPorts(ports map[PublicPort]bool) []PublicPort {
	out := make([]PublicPort, 0, len(ports))
	for p := range ports {
		out = append(out, p)
	}
	slices.SortFunc(out, comparePublicPorts)
	return out
}
