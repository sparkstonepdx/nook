package core

// An app's Docker switch: with it on, the app's processes get the docker group, so they can use the server's
// Docker daemon (a CI runner's container jobs). That is root on this server in all but name, and containers
// run outside the app's own sandbox and limits, so it's an admin's choice per app, never a default. The switch
// is a file in the state folder; Docker itself comes from the distro (a store entry's serverPackages: docker.io).

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"

	"github.com/sparkstonepdx/nook/internal/config"
)

func dockerPath(app string) string { return filepath.Join(config.StateDir, app+".docker") }

// AppDocker reports whether app's processes may use Docker.
func AppDocker(app string) bool {
	_, err := os.Stat(dockerPath(app))
	return err == nil
}

// dockerInstalled is "yes" when Docker is on this server (its group exists), for the dashboard.
func dockerInstalled() string {
	if _, err := user.LookupGroup("docker"); err != nil {
		return ""
	}
	return "yes"
}

// dockerLines is the unit lines that give an app the docker group, when its switch is on and Docker is installed.
func dockerLines(app string) string {
	return dockerUnitLines(AppDocker(app), dockerInstalled() != "")
}

func dockerUnitLines(on, installed bool) string {
	if !on || !installed { // a unit with a group that doesn't exist won't start
		return ""
	}
	return "# Docker: the app's switch is on (nook-admin docker)\nSupplementaryGroups=docker\n"
}

// SetDockerQuiet sets the switch without syncing: for an install, whose deploy syncs the app next.
func (h *Host) SetDockerQuiet(app string, on bool) error {
	if !on {
		return os.Remove(dockerPath(app))
	}
	if _, err := user.LookupGroup("docker"); err != nil {
		return errors.New("Docker isn't installed on this server (apt-get install docker.io)")
	}
	os.MkdirAll(config.StateDir, 0o700)
	h.say("%s: may use Docker, which is root on this server: what it runs isn't held by its sandbox or limits", app)
	return config.WriteAtomic(dockerPath(app), []byte("on\n"), 0o600)
}

// SetDocker turns app's Docker switch on or off and restarts its sites with the change.
func (h *Host) SetDocker(app string, on bool) error {
	if _, err := LookupApp(app); err != nil {
		return err
	}
	os.MkdirAll(config.StateDir, 0o700)
	if on {
		if _, err := user.LookupGroup("docker"); err != nil {
			return errors.New("Docker isn't installed on this server (apt-get install docker.io)")
		}
		if err := config.WriteAtomic(dockerPath(app), []byte("on\n"), 0o600); err != nil {
			return err
		}
		h.say("%s: may use Docker, which is root on this server: what it runs isn't held by its sandbox or limits", app)
	} else {
		if err := os.Remove(dockerPath(app)); err != nil && !os.IsNotExist(err) {
			return err
		}
		h.say("%s: no Docker", app)
	}
	return h.Sync(app)
}
