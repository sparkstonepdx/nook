package core

import "testing"

// The docker group goes into an app's units only while its switch is on, and only where Docker is installed: a
// unit naming a group that doesn't exist won't start.
func TestDockerUnitLines(t *testing.T) {
	if dockerUnitLines(false, true) != "" || dockerUnitLines(true, false) != "" {
		t.Fatal("docker group without the switch, or without Docker")
	}
	if got := dockerUnitLines(true, true); got != "# Docker: the app's switch is on (nook-admin docker)\nSupplementaryGroups=docker\n" {
		t.Fatalf("got %q", got)
	}
}
