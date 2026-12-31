package main

// Putting a store update in place. It's two steps, so nook-admin can note which folder is the update's before
// anything changes, and so doing either again after a crash is safe.

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/sparkstonepdx/nook/internal/publishing"
)

// lockSites keeps two deploys of one app from swapping folders at the same time. The lock goes with the process.
func lockSites(sites string) (unlock func()) {
	folder, err := os.Open(sites)
	if err != nil {
		die("%v", err)
	}
	if err := syscall.Flock(int(folder.Fd()), syscall.LOCK_EX); err != nil {
		die("%v", err)
	}
	return func() { folder.Close() }
}

func stagedName(site string) string { return ".update-" + site }

// stageUpdate unpacks a package beside the builds and returns its folder's version, which it keeps when it's moved.
func stageUpdate(site string, r io.Reader, max int64) (string, error) {
	if err := unpack(stagedName(site), r, max); err != nil {
		return "", err
	}
	staged := filepath.Join(home(), "builds", stagedName(site))
	exec.Command("chmod", "-R", "u+rwX,go-w", staged).Run()
	return publishing.FolderVersion(publishing.CurrentFolder, staged)
}

// versionAt is a folder's version, or empty when there's no folder.
func versionAt(folder string) string {
	version, _ := publishing.FolderVersion(publishing.CurrentFolder, folder)
	return version
}

// swapUpdate puts the staged folder in place of before, unless something else is there by now.
func swapUpdate(site, version, before string) (exitCode int) {
	sites := filepath.Join(home(), "sites")
	defer lockSites(sites)()
	staged := filepath.Join(home(), "builds", stagedName(site))
	target, old := filepath.Join(sites, site), filepath.Join(sites, ".old-"+site)
	current := versionAt(target)
	if current == version {
		return 0
	}
	stoppedHalfWay := current == "" && before != "" && versionAt(old) == before
	if current != before && !stoppedHalfWay {
		return publishing.ExitReplaced
	}
	if versionAt(staged) != version {
		fmt.Fprintln(os.Stderr, "the unpacked files are gone")
		return 1
	}
	if !stoppedHalfWay && current != "" {
		os.RemoveAll(old)
		if err := os.Rename(target, old); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	if err := os.Rename(staged, target); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	os.RemoveAll(old)
	return 0
}
