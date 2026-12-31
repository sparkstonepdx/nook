package install

import (
	"strings"
	"testing"
)

// These read the unit's text. Nothing here runs systemd.
func TestSyncServiceHasNoStartLimit(t *testing.T) {
	unit, _, _ := strings.Cut(syncService, "[Service]")
	if !strings.Contains(unit, "\nStartLimitIntervalSec=0\n") {
		t.Fatalf("a burst of deploys would stop it, and the setting belongs under [Unit]:\n%s", syncService)
	}
	if !strings.Contains(syncService, "Type=oneshot") {
		t.Fatal("the helper waits for each sync to finish, which systemctl start does for a oneshot")
	}
}
