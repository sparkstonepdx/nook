package install

import (
	"strings"
	"testing"
)

// core.RestartStale looks at the process as soon as "systemctl restart" returns. Only with Type=exec is it running
// nook by then; otherwise it can still be systemd's own starter, which looks like an old binary.
func TestRestartWaitsForTheProgram(t *testing.T) {
	for name, unit := range map[string]string{"nook-web": webUnit, "nook-helper": helperUnit} {
		if !strings.Contains(unit, "\nType=exec\n") {
			t.Errorf("%s.service doesn't have Type=exec", name)
		}
	}
}
