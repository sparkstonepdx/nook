// Package configtest moves every path nook uses under a test's own folder.
package configtest

import (
	"path/filepath"
	"testing"

	"github.com/sparkstonepdx/nook/internal/config"
)

// Under puts nook's paths under a temporary folder until the test ends, and returns that folder.
func Under(t *testing.T) string {
	root := t.TempDir()
	At(t, root)
	return root
}

// At is Under in a folder of the test's choice, which can have an earlier run's files in it.
func At(t *testing.T, root string) {
	for _, path := range []*string{
		&config.ConfigFile, &config.DashboardEnv, &config.UpdateEnv, &config.GrantsFile, &config.PortsFile, &config.FirewallFile,
		&config.TokensFile, &config.BindingsFile, &config.StoreFile, &config.StateDir, &config.EnvDir, &config.SSHKeysDir,
		&config.LogDir, &config.LibDir, &config.WWWDir, &config.PublishDir, &config.CaddyLoaded, &config.UnwatchedDir, &config.SyncAskedDir, &config.PausedDir, &config.HeldDir, &config.LastHold,
		&config.RuntimeDir, &config.CaddyDir, &config.CaddyAppsDir, &config.AdminCaddy, &config.Caddyfile, &config.WebStateDir,
		&config.HelperSocket, &config.WebSocket, &config.LockFile, &config.AppsDir, &config.UnitsDir, &config.AppBin, &config.HostBin,
	} {
		original := *path
		*path = filepath.Join(root, original)
		t.Cleanup(func() { *path = original })
	}
}
