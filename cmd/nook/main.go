// nook: the user-level side of nook. It only ever acts as whoever runs it; no root code lives here.
// App users (and their deploy keys, through ssh-gate) use `nook site ...`.
package main

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/gate"
	"github.com/sparkstonepdx/nook/internal/names"
	"github.com/sparkstonepdx/nook/internal/publishing"
	"github.com/sparkstonepdx/nook/internal/tarx"
)

var version = "dev"

// deployWait is how long a deploy stays to say how it went. It goes live by itself after that too.
// (A var for tests.)
var deployWait = 30 * time.Second

const usage = `nook: deploy and manage this app's sites.

  nook site deploy DIR SITE     publish DIR (atomic swap). SITE: "blog" = blog.<default domain>,
                               "client.com" / "www.client.com" = exactly that (needs a grant)
  nook site rm SITE             take it down
  nook site restart SITE        restart a running app
  nook site list                what's in sites/
  nook site logs SITE [N]       last N lines (default 100) of a running app's log
  nook version

A folder with an executable "run" is started as a service on $PORT; anything else is served as static files.
Admin commands (create, delete, sync, grant, env, invite, update) are in nook-admin, as root.
`

// removeTree deletes dir and everything in it. Builds often ship read-only folders, whose files can't be
// unlinked until the folder is writable again, so it makes them writable first (only what this user owns).
// It never follows symlinks, and fails if anything is left.
func removeTree(dir string) error {
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return nil
	}
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Type()&os.ModeSymlink == 0 {
			os.Chmod(p, 0o700)
		}
		return nil
	})
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("%s is still there", dir)
	}
	return nil
}

func die(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...); os.Exit(1) }

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println(version)
	case "site":
		os.Exit(site(os.Args[2:]))
	case "ssh-gate":
		sshGate()
	case "internal-pack": // run by nook-admin as this app's user
		if len(os.Args) != 4 {
			os.Exit(2)
		}
		max, _ := strconv.ParseInt(os.Args[3], 10, 64)
		if err := tarx.Pack(os.Args[2], os.Stdout, max); err != nil {
			die("%v", err)
		}
	case "internal-unpack": // run by nook-admin as this app's user: a deploy API upload (tar.gz on stdin) into builds/NAME
		if len(os.Args) != 4 || !names.Site(os.Args[2]) {
			os.Exit(2)
		}
		max, _ := strconv.ParseInt(os.Args[3], 10, 64)
		if err := unpack(os.Args[2], os.Stdin, max); err != nil {
			die("%v", err)
		}
	case "internal-stage": // run by nook-admin as this app's user: a store package (tar.gz on stdin), ready to swap in; prints its version
		if len(os.Args) != 4 || !names.Site(os.Args[2]) {
			os.Exit(2)
		}
		max, _ := strconv.ParseInt(os.Args[3], 10, 64)
		version, err := stageUpdate(os.Args[2], os.Stdin, max)
		if err != nil {
			die("%v", err)
		}
		fmt.Println(version)
	case "internal-swap": // run by nook-admin as this app's user: the staged VERSION in place of BEFORE ("" for none)
		if len(os.Args) != 5 || !names.Site(os.Args[2]) {
			os.Exit(2)
		}
		os.Exit(swapUpdate(os.Args[2], os.Args[3], os.Args[4]))
	case "internal-read-manifest": // run by nook-admin as this app's user: sites/SITE/nook.json
		if len(os.Args) != 3 || !names.Site(os.Args[2]) {
			os.Exit(2)
		}
		readCapped(filepath.Join(home(), "sites", os.Args[2], "nook.json"), 16<<10)
	case "internal-read-docs": // run by nook-admin as this app's user: the file sites/SITE/nook.json names as its docs
		if len(os.Args) != 3 || !names.Site(os.Args[2]) {
			os.Exit(2)
		}
		if err := readDocs(filepath.Join(home(), "sites", os.Args[2]), os.Stdout); err != nil {
			die("%v", err)
		}
	case "internal-read-env": // run by nook-admin as this app's user
		readCapped(filepath.Join(home(), "secrets.env"), 64<<10)
	case "internal-read-keys": // migration from the old layout, run as this app's user
		readCapped(filepath.Join(home(), ".ssh", "authorized_keys"), 64<<10)
	case "create", "delete", "sync", "grant", "env", "invite", "update":
		if os.Geteuid() == 0 {
			syscall.Exec(config.HostBin, append([]string{config.HostBin}, os.Args[1:]...), os.Environ())
		}
		die("%s is an admin command: run nook-admin %s as root", os.Args[1], os.Args[1])
	default:
		fmt.Print(usage)
		os.Exit(2)
	}
}

func readCapped(path string, max int64) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, max))
	os.Stdout.Write(b)
}

func home() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	u, _ := user.Current()
	return u.HomeDir
}

// appName is this user's app (user nook-<name>, home /srv/nook/<name>).
func appName() string {
	u, err := user.Current()
	if err == nil && strings.HasPrefix(u.Username, "nook-") {
		return strings.TrimPrefix(u.Username, "nook-")
	}
	return filepath.Base(home())
}

func site(args []string) int {
	if len(args) == 0 {
		fmt.Print(usage)
		return 2
	}
	sites := filepath.Join(home(), "sites")
	if fi, err := os.Stat(sites); err != nil || !fi.IsDir() {
		die("nook: run this as an app user")
	}
	check := func(s string) {
		if !names.Site(s) {
			die("bad site name: '%s' (a subdomain like blog, or a hostname like client.com)", s)
		}
	}
	switch args[0] {
	case "deploy":
		// --move takes DIR instead of copying it: what the deploy API and store installs use, since their
		// upload is unpacked fresh each time. A DIR rsync keeps updating (SSH deploys) is copied and kept.
		move := len(args) == 4 && args[1] == "--move"
		if move {
			args = append(args[:1], args[2:]...)
		}
		if len(args) != 3 {
			die("usage: nook site deploy [--move] DIR SITE")
		}
		src, s := args[1], args[2]
		check(s)
		if fi, err := os.Stat(src); err != nil || !fi.IsDir() {
			die("%s isn't a folder", src)
		}
		next, old := filepath.Join(sites, ".new-"+s), filepath.Join(sites, ".old-"+s)
		unlock := lockSites(sites)
		os.RemoveAll(next)
		os.RemoveAll(old)
		if move {
			if err := os.Rename(src, next); err != nil {
				die("%v", err)
			}
		} else if out, err := exec.Command("cp", "-a", src, next).CombinedOutput(); err != nil {
			die("copy failed: %s", out)
		}
		exec.Command("chmod", "-R", "u+rwX,go-w", next).Run()
		dst := filepath.Join(sites, s)
		if _, err := os.Lstat(dst); err == nil {
			os.Rename(dst, old)
		}
		if err := os.Rename(next, dst); err != nil {
			die("%v", err)
		}
		os.RemoveAll(old)
		unlock()
		kind := "static"
		var man struct {
			Kind string `json:"kind"`
		}
		if b, err := os.ReadFile(filepath.Join(dst, "nook.json")); err == nil && json.Unmarshal(b, &man) == nil && man.Kind == "runtime" {
			kind = "runtime" // published for other apps to run, never served
		}
		if fi, err := os.Stat(filepath.Join(dst, "run")); err == nil && fi.Mode()&0o111 != 0 {
			kind = "running app"
			var m struct {
				Kind string `json:"kind"`
			}
			if b, err := os.ReadFile(filepath.Join(dst, "nook.json")); err == nil && json.Unmarshal(b, &m) == nil {
				switch m.Kind {
				case "cron":
					kind = "cron job"
				case "service":
					kind = "service"
				}
			}
		}
		status := publishing.Await(appName(), dst, deployWait)
		if status.State.Answer() == publishing.AnswerLive {
			fmt.Printf("deployed %s (%s)\n", s, kind)
		} else {
			fmt.Printf("deployed %s (%s), but %s: %s\n", s, kind, map[bool]string{true: "it isn't live yet", false: "it isn't live"}[status.State.Answer() == publishing.AnswerWaiting], status.Reason())
		}
		return status.State.Answer().ExitCode()
	case "rm":
		if len(args) != 2 {
			die("usage: nook site rm SITE")
		}
		check(args[1])
		for _, dir := range []string{filepath.Join(sites, args[1]), filepath.Join(home(), "builds", args[1])} {
			if err := removeTree(dir); err != nil {
				die("couldn't remove %s: %v", args[1], err)
			}
		}
		fmt.Printf("removed %s\n", args[1])
	case "restart":
		if len(args) != 2 {
			die("usage: nook site restart SITE")
		}
		check(args[1])
		if fi, err := os.Stat(filepath.Join(sites, args[1], "run")); err != nil || fi.Mode()&0o111 == 0 {
			die("%s is not a running app", args[1])
		}
		if err := os.WriteFile(filepath.Join(sites, ".restart-"+args[1]), nil, 0o600); err != nil {
			die("couldn't ask nook to restart %s: %v", args[1], err)
		}
		fmt.Printf("asked nook to restart %s. To see how it went: nook site logs %s\n", args[1], args[1])
	case "list":
		entries, _ := os.ReadDir(sites)
		var out []string
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") || !e.IsDir() {
				continue
			}
			kind := "static"
			if fi, err := os.Stat(filepath.Join(sites, e.Name(), "run")); err == nil && fi.Mode()&0o111 != 0 {
				kind = "running app"
			}
			out = append(out, fmt.Sprintf("%s  (%s)", e.Name(), kind))
		}
		sort.Strings(out)
		for _, l := range out {
			fmt.Println(l)
		}
	case "logs":
		if len(args) < 2 {
			die("usage: nook site logs SITE [N]")
		}
		check(args[1])
		n := "100"
		if len(args) == 3 {
			n = args[2]
		}
		if _, err := strconv.Atoi(n); err != nil {
			die("N must be a number")
		}
		cmd := exec.Command("tail", "-n", n, filepath.Join(config.LogDir, appName(), args[1]+".log"))
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if cmd.Run() != nil {
			fmt.Printf("no log for %s yet\n", args[1])
		}
	default:
		fmt.Print(usage)
		return 2
	}
	return 0
}

// sshGate is every app user's SSH session (sshd ForceCommand): rsync uploads into builds/ and `nook site`.
func sshGate() {
	os.Chdir(home())
	words, err := gate.Split(os.Getenv("SSH_ORIGINAL_COMMAND"))
	if err == nil {
		var kind string
		kind, err = gate.Check(words)
		if err == nil {
			switch kind {
			case gate.App:
				os.Exit(site(words[2:]))
			case gate.Rsync:
				os.MkdirAll(filepath.Join(home(), "builds"), 0o700)
				path, lerr := exec.LookPath("rsync")
				if lerr != nil {
					die("rsync isn't installed on the server")
				}
				syscall.Exec(path, words, []string{"HOME=" + home(), "PATH=/usr/bin:/bin"})
			}
		}
	}
	die("nook: %v", err)
}

// unpack extracts a gzipped tar into ~/builds/NAME, replacing what was there. Only plain files and folders are
// accepted (tarx.Extract); a broken or oversized upload leaves the previous build alone.
func unpack(name string, r io.Reader, max int64) error {
	builds := filepath.Join(home(), "builds")
	if err := os.MkdirAll(builds, 0o700); err != nil {
		return err
	}
	zr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("upload isn't a .tar.gz: %v", err)
	}
	tmp, err := os.MkdirTemp(builds, ".upload-")
	if err != nil {
		return err
	}
	os.Remove(tmp) // Extract creates it, so nothing inside can predate the upload
	if err := tarx.Extract(zr, tmp, max); err != nil {
		os.RemoveAll(tmp)
		if err == tarx.ErrTooBig {
			return fmt.Errorf("the site is bigger than %d bytes unpacked", max)
		}
		return fmt.Errorf("upload: %v", err)
	}
	dst, old := filepath.Join(builds, name), filepath.Join(builds, ".old-"+name)
	os.RemoveAll(old)
	if _, err := os.Lstat(dst); err == nil {
		os.Rename(dst, old)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	os.RemoveAll(old)
	return nil
}
