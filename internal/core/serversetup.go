package core

// Setting up another server from the dashboard (#111, step A). You give a fresh Debian VPS's address and an SSH
// login (a password or a private key); nook installs itself there and, if you asked, moves this server onto it.
//
//	1. scan     ssh-keyscan reads the server's host keys; the dashboard shows their fingerprints to check
//	            against the VPS provider's console. Setup only goes on with the fingerprint you confirmed.
//	2. connect  the login you gave is used once, to put this server's own key (/etc/nook/ssh/id_ed25519) in
//	            the server's authorized_keys. The password or key is never written anywhere.
//	3. check    Debian, root or passwordless sudo
//	4. install  setup-server.sh from GitHub, as in the README
//	5. secure   (when asked) your own public key into the login user's authorized_keys, and password logins off
//	            (/etc/ssh/sshd_config.d/00-nook.conf, checked with sshd -t before ssh reloads)
//	6. move     (when asked) this server makes a pairing code and the new one runs `nook-admin move from`
//	            with it: the same move as nook-admin move, driven from here
//	7. finish   this server's key comes out of the new server's authorized_keys again, unless you asked to keep
//	            it (your own server, not a client's) and setup went through: then it stays, and the new server's
//	            host key goes in /etc/nook/ssh/known_hosts, for getting in when nook there is down
//
// One setup runs at a time; its progress is /var/lib/nook/server-setup.json, which the dashboard polls.

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/sparkstonepdx/nook/internal/rpc"
	"github.com/sparkstonepdx/nook/internal/token"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/names"
)

const (
	SetupScan    = "scan"
	SetupConnect = "connect"
	SetupCheck   = "check"
	SetupInstall = "install"
	SetupSecure  = "secure"
	SetupAddress = "address"
	SetupLink    = "link"
	SetupOwn     = "own"
	SetupMove    = "move"
	SetupFinish  = "finish"
)

// setupScript is what the new server runs to install nook (a var for tests). Not `curl … | sh`: a fresh Debian
// image can come without curl, and then sh reads nothing and "succeeds". So the script goes to a file first, by
// curl, or wget, or curl installed for it (setup-server.sh installs curl itself as its first step), and each step
// stops the next if it fails.
var setupScript = `set -e
url=https://raw.githubusercontent.com/sparkstonepdx/nook/main/setup-server.sh
f=$(mktemp)
trap 'rm -f "$f"' EXIT
if command -v curl >/dev/null 2>&1; then curl -fsSL "$url" -o "$f"
elif command -v wget >/dev/null 2>&1; then wget -q -O "$f" "$url"
else
  echo "installing curl"
  apt-get update -qq
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq curl ca-certificates >/dev/null
  curl -fsSL "$url" -o "$f"
fi
sh "$f"`

var (
	setupFile   = func() string { return filepath.Join(config.LibDir, "server-setup.json") }
	sshDir      = "/etc/nook/ssh"
	setupHostRE = regexp.MustCompile(`^(?:[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)*[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	setupUserRE = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	fingerRE    = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
)

// SetupTarget is the server being set up.
type SetupTarget struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	User string `json:"user"`
}

func (t SetupTarget) check() (SetupTarget, error) {
	t.Host = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(t.Host), "["), "]"))
	t.Port = cmp.Or(t.Port, 22)
	t.User = cmp.Or(strings.TrimSpace(t.User), "root")
	if net.ParseIP(t.Host) == nil && !setupHostRE.MatchString(t.Host) {
		return t, fmt.Errorf("%q isn't a server address: give its IP or hostname", t.Host)
	}
	if t.Port < 1 || t.Port > 65535 {
		return t, errors.New("the SSH port is a number from 1 to 65535")
	}
	if !setupUserRE.MatchString(t.User) {
		return t, fmt.Errorf("%q isn't a Linux user name", t.User)
	}
	return t, nil
}

// HostKey is one of the server's SSH host keys.
type HostKey struct {
	Type        string `json:"type"`        // ED25519, ECDSA, RSA
	Fingerprint string `json:"fingerprint"` // SHA256:…
	line        string // the known_hosts line
}

// SetupJob is a setup's progress.
type SetupJob struct {
	SetupTarget
	Move        bool   `json:"move"`
	Address     string `json:"address,omitempty"` // the new server's dashboard address, set there
	DNS         bool   `json:"dns,omitempty"`     // its A record added through Cloudflare, at the start
	Link        bool   `json:"link,omitempty"`    // and linked with this server, once it answers there
	Own         bool   `json:"own,omitempty"`     // its own wildcard (*.address) and records, through Cloudflare
	Linked      bool   `json:"linked,omitempty"`
	linkID      string
	SSH         SetupSSH  `json:"ssh"`
	Fingerprint string    `json:"fingerprint"`
	Step        string    `json:"step"`
	Log         []string  `json:"log"`
	Started     time.Time `json:"started"`
	Updated     time.Time `json:"updated"`
	Done        bool      `json:"done,omitempty"`
	Error       string    `json:"error,omitempty"`
	Invite      string    `json:"invite,omitempty"` // the new server's first admin login, when it wasn't a move
}

const setupLogLines = 400

var (
	setupMu    sync.Mutex // one setup at a time
	setupJobMu sync.Mutex // the running job's fields
)

// ServerSetupStatus is the last setup, or nil. One that stopped writing 15 minutes ago died with its process.
func ServerSetupStatus() *SetupJob {
	b, err := os.ReadFile(setupFile())
	if err != nil {
		return nil
	}
	var j SetupJob
	if json.Unmarshal(b, &j) != nil {
		return nil
	}
	if !j.Done && time.Since(j.Updated) > 15*time.Minute {
		j.Done, j.Error = true, "the setup stopped (nook restarted while it ran): start it again"
	}
	return &j
}

// ScanHostKeys reads the server's host keys and their fingerprints, to check before setting it up.
func ScanHostKeys(t SetupTarget) ([]HostKey, error) {
	t, err := t.check()
	if err != nil {
		return nil, err
	}
	if err := needSSH(); err != nil {
		return nil, err
	}
	out, err := sshKeyscan(t.Host, t.Port)
	if err != nil {
		return nil, fmt.Errorf("couldn't read %s's SSH host keys on port %d (is it up, and is that the SSH port?): %v", t.Host, t.Port, strings.TrimSpace(out))
	}
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("couldn't reach SSH on %s port %d: is the server up, and is that its SSH port?", t.Host, t.Port)
	}
	var keys []HostKey
	for _, l := range lines {
		f, err := RunInput(l+"\n", "ssh-keygen", "-lf", "-")
		if err != nil {
			continue
		}
		// "256 SHA256:… host (ED25519)"
		w := strings.Fields(f)
		if len(w) < 4 || !fingerRE.MatchString(w[1]) {
			continue
		}
		keys = append(keys, HostKey{Type: strings.Trim(w[len(w)-1], "()"), Fingerprint: w[1], line: l})
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%s answered on port %d but gave no SSH host keys", t.Host, t.Port)
	}
	return keys, nil
}

// SetupLogin is how to log in the first time: a password or a private key (without a passphrase).
type SetupLogin struct {
	Password string
	Key      string
}

// SetupSSH is what to change about SSH on the new server: a public key of yours to log in with, and password
// logins off.
type SetupSSH struct {
	PublicKey  string `json:"publicKey,omitempty"`
	NoPassword bool   `json:"noPassword,omitempty"`
	// KeepKey leaves this server's own key on the new one (for your own servers, not a client's): a way in for
	// fixing nook there when it's down. Its host key is kept beside it, in /etc/nook/ssh/known_hosts.
	KeepKey bool `json:"keepKey,omitempty"`
}

// checkPublicKey is key as one authorized_keys line, if it's an SSH public key.
func checkPublicKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	if strings.Contains(key, "PRIVATE KEY") {
		return "", errors.New("that's a private key: give the public one (the .pub file beside it), and keep the private key to yourself")
	}
	if strings.ContainsAny(key, "\r\n") {
		return "", errors.New("give one public key, on one line")
	}
	w := strings.Fields(key)
	if len(w) < 2 || !regexp.MustCompile(`^(ssh-(ed25519|rsa)|ecdsa-sha2-nistp(256|384|521)|sk-(ssh-ed25519|ecdsa-sha2-nistp256)@openssh\.com)$`).MatchString(w[0]) {
		return "", errors.New("that isn't an SSH public key (it starts with ssh-ed25519, ssh-rsa or ecdsa-sha2-…)")
	}
	if _, err := RunInput(key+"\n", "ssh-keygen", "-lf", "-"); err != nil {
		return "", errors.New("that SSH public key doesn't read: copy the whole line from the .pub file")
	}
	return key, nil
}

// SetupServer checks what it can, then sets the server up in the background (follow it in ServerSetupStatus).
// SetupThen is what to do once nook is installed: move this server there, or give it a dashboard address and
// link it with this one.
type SetupThen struct {
	Move    bool
	Address string
	DNS     bool // add Address's record through Cloudflare first
	Link    bool
	// Own gives it its own domain: *.Address's record too, then over the link, Address as its default domain, a
	// wildcard certificate for it with this server's Cloudflare token, and its own records for names outside it.
	Own bool
}

func (h *Host) SetupServer(t SetupTarget, fingerprint string, login SetupLogin, sshOpts SetupSSH, then SetupThen) error {
	t, err := t.check()
	if err != nil {
		return err
	}
	move := then.Move
	then.Address = strings.ToLower(strings.TrimSpace(then.Address))
	if then.Move {
		then.Address, then.Link = "", false
	}
	if then.Address == "" {
		then.DNS, then.Own = false, false
	}
	if then.Own && (!then.DNS || !then.Link) {
		return errors.New("its own domain needs its record added through Cloudflare and the link: it gets the token over the link")
	}
	if then.Address != "" {
		if !names.Host(then.Address) {
			return fmt.Errorf("%q isn't a hostname", then.Address)
		}
		if then.DNS {
			if net.ParseIP(t.Host) == nil {
				return errors.New("adding its DNS record needs the server's IP address as its address")
			}
			if !CloudflareSees(then.Address) {
				return fmt.Errorf("no saved Cloudflare token can set records for %s (Domains → Certificates sets one up)", then.Address)
			}
		} else if err := pointsAt(then.Address, t.Host); err != nil {
			return err
		}
	}
	if then.Link {
		if _, err := linkSelf(); err != nil {
			return err
		}
	}
	if sshOpts.PublicKey != "" {
		if sshOpts.PublicKey, err = checkPublicKey(sshOpts.PublicKey); err != nil {
			return err
		}
	}
	if sshOpts.NoPassword && sshOpts.PublicKey == "" && login.Key == "" {
		return errors.New("turning password logins off needs a key to log in with: add your public key, or log in with your private key")
	}
	if !fingerRE.MatchString(strings.TrimSpace(fingerprint)) {
		return errors.New("check the server's fingerprint first")
	}
	if login.Password == "" && strings.TrimSpace(login.Key) == "" {
		return errors.New("give the server's root password or a private key that logs in")
	}
	if move {
		if err := canMoveAway(); err != nil {
			return err
		}
		if !LoadBackupConfig().Configured() {
			return errors.New("set up backups first (Backups page): moving goes through them")
		}
		if config.LoadDashboard().Host == "" {
			return errors.New("set the dashboard's address first (Domains page): the new server reaches this one there")
		}
	}
	if !setupMu.TryLock() {
		return errors.New("a server is already being set up")
	}
	if j := ServerSetupStatus(); j != nil && !j.Done {
		setupMu.Unlock()
		return errors.New("a server is already being set up")
	}
	now := time.Now().UTC()
	j := &SetupJob{SetupTarget: t, Move: move, Address: then.Address, DNS: then.DNS, Link: then.Link, Own: then.Own, SSH: sshOpts, Fingerprint: strings.TrimSpace(fingerprint), Step: SetupScan, Started: now, Updated: now, Log: []string{}}
	saveSetup(j)
	go func() {
		defer setupMu.Unlock()
		// a restore can go quiet for a long while: keep the job fresh so it doesn't read as dead
		alive := time.NewTicker(time.Minute)
		stop := make(chan struct{})
		go func() {
			for {
				select {
				case <-alive.C:
					saveSetup(j)
				case <-stop:
					return
				}
			}
		}()
		err := h.runSetup(j, login)
		alive.Stop()
		close(stop)
		if err != nil {
			j.line("stopped: " + err.Error())
		}
		setupJobMu.Lock()
		j.Done = true
		if err != nil {
			j.Error = err.Error()
		}
		setupJobMu.Unlock()
		saveSetup(j)
	}()
	return nil
}

func saveSetup(j *SetupJob) {
	setupJobMu.Lock()
	j.Updated = time.Now().UTC()
	b, _ := json.Marshal(j)
	setupJobMu.Unlock()
	os.MkdirAll(filepath.Dir(setupFile()), 0o755)
	config.WriteAtomic(setupFile(), b, 0o600)
}

func (j *SetupJob) step(s string) {
	setupJobMu.Lock()
	j.Step = s
	setupJobMu.Unlock()
	saveSetup(j)
}

func (j *SetupJob) line(s string) {
	setupJobMu.Lock()
	defer setupJobMu.Unlock()
	j.Log = append(j.Log, s)
	if len(j.Log) > setupLogLines {
		j.Log = j.Log[len(j.Log)-setupLogLines:]
	}
}

// lines is a writer that adds what's written to the job's log a line at a time.
type lines struct {
	j    *SetupJob
	part string
	last time.Time
}

func (w *lines) Write(b []byte) (int, error) {
	s := w.part + strings.ReplaceAll(string(b), "\r", "\n")
	parts := strings.Split(s, "\n")
	w.part = parts[len(parts)-1]
	for _, l := range parts[:len(parts)-1] {
		if strings.TrimSpace(l) != "" {
			w.j.line(l)
		}
	}
	if time.Since(w.last) > 500*time.Millisecond {
		w.last = time.Now()
		saveSetup(w.j)
	}
	return len(b), nil
}

func (w *lines) flush() {
	if strings.TrimSpace(w.part) != "" {
		w.j.line(w.part)
	}
	w.part = ""
	saveSetup(w.j)
}

func (h *Host) runSetup(j *SetupJob, login SetupLogin) (err error) {
	t := j.SetupTarget
	work, err := os.MkdirTemp("", "nook-setup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	// 1. the host key you checked, and only that server's keys, in a known_hosts of its own
	j.line(fmt.Sprintf("reading %s's host keys", t.Host))
	keys, err := ScanHostKeys(t)
	if err != nil {
		return err
	}
	var known []string
	for _, k := range keys {
		if k.Fingerprint == j.Fingerprint {
			known = append(known, k.line)
		}
	}
	if len(known) == 0 {
		return fmt.Errorf("%s's host key isn't the one you checked (%s) any more: check it again before going on", t.Host, j.Fingerprint)
	}
	// its address's record first, so it has spread by the time nook asks for a certificate there
	if j.DNS {
		var out strings.Builder
		if err := New(&out).PointAt(j.Address, t.Host); err != nil {
			return fmt.Errorf("adding %s's DNS record: %v", j.Address, err)
		}
		if j.Own {
			if err := New(&out).PointAt("*."+j.Address, t.Host); err != nil {
				return fmt.Errorf("adding *.%s's DNS record: %v", j.Address, err)
			}
		}
		j.line(strings.TrimSpace(out.String()))
	}
	kh := filepath.Join(work, "known_hosts")
	if err := os.WriteFile(kh, []byte(strings.Join(known, "\n")+"\n"), 0o600); err != nil {
		return err
	}

	// 2. this server's key in, with the login you gave
	j.step(SetupConnect)
	pub, err := ownSSHKey()
	if err != nil {
		return err
	}
	j.line(fmt.Sprintf("logging in as %s with the %s you gave, once, to add this server's key", t.User, map[bool]string{true: "password", false: "key"}[login.Password != ""]))
	first, err := firstLogin(work, login)
	if err != nil {
		return err
	}
	q := shellQuote(pub)
	add := "umask 077; mkdir -p ~/.ssh && touch ~/.ssh/authorized_keys && (grep -qxF " + q + " ~/.ssh/authorized_keys || printf '%s\\n' " + q + " >> ~/.ssh/authorized_keys)"
	if out, err := sshRun(t, kh, first, add, nil); err != nil {
		return fmt.Errorf("couldn't log in as %s: %s", t.User, sshError(out, err))
	}
	key := sshAuth{key: filepath.Join(sshDir, "id_ed25519")}
	defer func() {
		// 7. kept, for your own server set up all right; otherwise out again, whatever happened. A failed setup's step
		// stays the one that failed.
		if err == nil {
			j.step(SetupFinish)
		}
		if err == nil && j.SSH.KeepKey {
			if kerr := keepHost(t, kh); kerr != nil {
				j.line("kept this server's key there, but couldn't note where: " + kerr.Error())
			}
			j.line(fmt.Sprintf("kept this server's key (%s) in %s's authorized_keys there, for getting in if nook there is down", strings.Fields(pub)[len(strings.Fields(pub))-1], t.User))
			saveSetup(j)
			return
		}
		del := "f=~/.ssh/authorized_keys; grep -vxF " + q + " \"$f\" > \"$f.nook\"; cat \"$f.nook\" > \"$f\"; rm -f \"$f.nook\""
		if out, err := sshRun(t, kh, key, del, nil); err != nil {
			j.line("couldn't take this server's key back out of " + t.User + "'s authorized_keys there (" + sshError(out, err) + "): remove the line ending in " + strings.Fields(pub)[len(strings.Fields(pub))-1])
		} else {
			j.line("took this server's key back out of the new server")
		}
		saveSetup(j)
	}()

	// 3. what it is
	j.step(SetupCheck)
	out, err := sshRun(t, kh, key, `. /etc/os-release 2>/dev/null; echo "os=$ID $VERSION_ID"; echo "uid=$(id -u)"; sudo -n true 2>/dev/null && echo sudo=yes; command -v nook-admin >/dev/null && echo nook=yes; true`, nil)
	if err != nil {
		return fmt.Errorf("logged in once, but not with this server's key: %s", sshError(out, err))
	}
	facts := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			facts[k] = v
		}
	}
	if !strings.HasPrefix(facts["os"], "debian ") {
		return fmt.Errorf("%s runs %s: nook needs Debian (12 or newer)", t.Host, cmp.Or(strings.TrimSpace(facts["os"]), "an unknown system"))
	}
	sudo := ""
	if facts["uid"] != "0" {
		if facts["sudo"] != "yes" {
			return fmt.Errorf("%s isn't root there and can't sudo without a password: log in as root, or give %s passwordless sudo", t.User, t.User)
		}
		sudo = "sudo -n "
	}
	j.line(fmt.Sprintf("%s, %s", facts["os"], map[bool]string{true: "logged in as root", false: "with sudo"}[sudo == ""]))

	// 4. nook
	j.step(SetupInstall)
	if facts["nook"] == "yes" {
		j.line("nook is already there: running the setup again (it's safe to re-run)")
	}
	w := &lines{j: j}
	out, err = sshRun(t, kh, key, sudo+"sh -c "+shellQuote(setupScript), w)
	w.flush()
	if err != nil {
		return fmt.Errorf("the install failed: %s", sshError(out, err))
	}
	if out, err := sshRun(t, kh, key, sudo+"sh -c 'command -v nook-admin'", nil); err != nil || !strings.Contains(out, "nook-admin") {
		return errors.New("the install ran but left no nook-admin there: see what it printed")
	}

	// 5. your key, and password logins off
	if j.SSH.PublicKey != "" || j.SSH.NoPassword {
		j.step(SetupSecure)
		if err := secureSSH(j, kh, key, sudo, login.Key != ""); err != nil {
			return err
		}
	}

	// 6. the move, or the first login
	if j.Move {
		j.step(SetupMove)
		code, err := h.PairCode()
		if err != nil {
			return err
		}
		w := &lines{j: j}
		out, err := sshRun(t, kh, key, sudo+"nook-admin move from "+shellQuote(code), w)
		w.flush()
		if err != nil {
			return fmt.Errorf("the move failed: %s", sshError(out, err))
		}
		return nil
	}
	// 7. its address, and the link
	if j.Address != "" {
		j.step(SetupAddress)
		if j.DNS {
			deadline := time.Now().Add(linkWait)
			for pointsAt(j.Address, t.Host) != nil {
				if time.Now().After(deadline) {
					return fmt.Errorf("%s still doesn't resolve to %s: check its record in Cloudflare", j.Address, t.Host)
				}
				time.Sleep(linkEvery)
			}
		}
		if out, err := sshRun(t, kh, key, sudo+"nook-admin dashboard-host "+shellQuote(j.Address), nil); err != nil {
			return fmt.Errorf("setting its dashboard address: %s", sshError(out, err))
		}
		j.line("its dashboard is at https://" + j.Address + " (once its certificate comes)")
	}
	if j.Link {
		j.step(SetupLink)
		if err := h.setupLink(j, kh, key, sudo); err != nil {
			return err
		}
	}
	if j.Own {
		j.step(SetupOwn)
		if err := setupOwn(j); err != nil {
			return err
		}
	}
	out, err = sshRun(t, kh, key, sudo+"nook-admin invite", nil)
	if err != nil {
		return fmt.Errorf("nook is installed, but making its first login failed: %s", sshError(out, err))
	}
	for _, f := range strings.Fields(out) {
		if strings.HasPrefix(f, "https://") && strings.Contains(f, "/invite?t=") && j.Invite == "" {
			setupJobMu.Lock()
			j.Invite = f // the address's when it has one: printed first
			setupJobMu.Unlock()
		}
	}
	if j.Invite == "" {
		return fmt.Errorf("nook is installed, but its first login link didn't come back: run nook-admin invite there")
	}
	if j.Linked {
		j.line("nook is installed and linked: your logins from here work there within a minute (or make one with the link)")
	} else {
		j.line("nook is installed: open the link to make its admin login")
	}
	return nil
}

// pointsAt says whether name resolves to the server at host (an address, or a name of its own).
var pointsAt = func(name, host string) error {
	want := map[string]bool{}
	if ip := net.ParseIP(host); ip != nil {
		want[ip.String()] = true
	} else if ips, err := net.LookupHost(host); err == nil {
		for _, ip := range ips {
			want[net.ParseIP(ip).String()] = true
		}
	}
	got, err := net.LookupHost(name)
	if err != nil {
		return fmt.Errorf("%s doesn't resolve yet: point its DNS (an A record) at %s first", name, host)
	}
	for _, ip := range got {
		if want[net.ParseIP(ip).String()] {
			return nil
		}
	}
	return fmt.Errorf("%s points at %s, not at %s: point its DNS at the new server first", name, strings.Join(got, ", "), host)
}

// linkWait is how long to wait for the new server's certificate (vars for tests).
var (
	linkWait  = 4 * time.Minute
	linkEvery = 5 * time.Second
	linkReady = func(address string) error {
		c := &http.Client{Timeout: 10 * time.Second}
		resp, err := c.Get("https://" + address + "/api/version")
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	}
)

// setupLink has the new server make a link code and takes it here: the same as making one there and pasting it
// here. With an address, it waits for the new server to answer there with a real certificate first; without one,
// the code names its IP and the fingerprint of the certificate authority there, which came over SSH, so it's
// trusted the way the SSH host key is.
func (h *Host) setupLink(j *SetupJob, kh string, key sshAuth, sudo string) error {
	deadline := time.Now().Add(linkWait)
	if j.Address != "" {
		j.line("waiting for " + j.Address + " to answer with its certificate")
		for {
			err := linkReady(j.Address)
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("%s didn't answer with a certificate within %s (%v): check its DNS, then link it from the Server page", j.Address, linkWait, err)
			}
			time.Sleep(linkEvery)
		}
	} else {
		j.line("linking at its IP address, trusting the certificate it showed over SSH")
	}
	var out string
	var err error
	for {
		if out, err = sshRun(j.SetupTarget, kh, key, sudo+"nook-admin link code", nil); err == nil {
			break
		}
		if time.Now().After(deadline) { // without an address, its certificate authority may take a moment to be made
			return fmt.Errorf("making a link code there: %s", sshError(out, err))
		}
		time.Sleep(linkEvery)
	}
	code := ""
	for _, f := range strings.Fields(out) {
		if linkRE.MatchString(f) {
			code = f
		}
	}
	if code == "" {
		return errors.New("its link code didn't come back: link it from the Server page")
	}
	l, err := h.LinkJoin(code, "")
	if err != nil {
		return fmt.Errorf("linking: %v", err)
	}
	setupJobMu.Lock()
	j.Linked, j.linkID = true, l.ID
	setupJobMu.Unlock()
	j.line("linked with " + l.Name)
	return nil
}

// setupOwn gives the new server its own domain, over the link: Address as its default domain, the Caddy plugin
// and a wildcard certificate for it with this server's Cloudflare token, and its own records turned on.
func setupOwn(j *SetupJob) error {
	tok, _, _, err := cfZone(j.Address)
	if err != nil {
		return err
	}
	// call asks the new server over the link; lost is a connection lost on the way (not an answer)
	call := func(req rpc.Request) (r rpc.Response, lost error) {
		req.By, req.Nonce = "setup", token.Nonce()
		b, _ := json.Marshal(req)
		out, err := LinkSend(j.linkID, "POST", "/api/v1/link/rpc", b)
		if err != nil {
			return r, err
		}
		json.Unmarshal(out, &r)
		return r, nil
	}
	run := func(what string, req rpc.Request) error {
		j.line(what)
		r, lost := call(req)
		if lost != nil {
			return fmt.Errorf("%s: %v", what, lost)
		}
		if r.Error != "" {
			return fmt.Errorf("%s: %s", what, r.Error)
		}
		return nil
	}
	// hasPlugin says whether its Caddy has the Cloudflare module
	hasPlugin := func() (bool, error) {
		r, lost := call(rpc.Request{Op: "certs"})
		if lost != nil {
			return false, lost
		}
		if r.Error != "" {
			return false, errors.New(r.Error)
		}
		var v CertsView
		json.Unmarshal(r.Data, &v)
		return v.Caddy.Modules["cloudflare"], nil
	}
	if err := run("its apps get names under "+j.Address, rpc.Request{Op: "setDefaultDomain", Params: map[string]string{"domain": j.Address}}); err != nil {
		return err
	}
	// Adding the plugin swaps Caddy's binary and restarts it, and Caddy is what the link reaches it through, so the
	// answer is usually lost: then wait for it to answer again, with the plugin.
	if has, _ := hasPlugin(); has {
		j.line("its Caddy has Cloudflare already")
	} else {
		const what = "adding Cloudflare to its Caddy (a few minutes)"
		j.line(what)
		r, lost := call(rpc.Request{Op: "caddyPlugin", Params: map[string]string{"provider": "cloudflare"}})
		if lost == nil && r.Error != "" {
			return fmt.Errorf("%s: %s", what, r.Error)
		}
		if lost != nil {
			j.line("its Caddy restarted with the plugin, so the answer was lost: waiting for it to answer again")
			deadline := time.Now().Add(ownPluginWait)
			for {
				has, err := hasPlugin()
				if has {
					break
				}
				if err == nil { // it answers, without the plugin
					return fmt.Errorf("%s: its Caddy came back without Cloudflare; add it on its Domains page, then the wildcard there", what)
				}
				if time.Now().After(deadline) {
					return fmt.Errorf("%s: it didn't answer again within %s (%v)", what, ownPluginWait, err)
				}
				time.Sleep(linkEvery)
			}
		}
	}
	if err := run("asking for *."+j.Address+"'s certificate with this server's Cloudflare token", rpc.Request{Op: "certSet", Params: map[string]string{"domain": j.Address, "provider": "cloudflare", "token": tok}}); err != nil {
		return err
	}
	return run("it adds records for its other names itself", rpc.Request{Op: "ownDNSSet", Params: map[string]string{"on": "true"}})
}

// ownPluginWait is how long setup waits for the new server's Caddy to come back with the Cloudflare plugin.
var ownPluginWait = 10 * time.Minute

// ---- ssh ----

type sshAuth struct {
	key      string // a private key file
	password string
	askpass  string // the script that hands ssh the password
}

// needSSH installs the OpenSSH client if the server doesn't have it.
func needSSH() error {
	if _, err := exec.LookPath("ssh"); err == nil {
		if _, err := exec.LookPath("ssh-keyscan"); err == nil {
			return nil
		}
	}
	if out, err := Run("apt-get", "install", "-y", "-qq", "openssh-client"); err != nil {
		return fmt.Errorf("installing the SSH client: %s", strings.TrimSpace(out))
	}
	return nil
}

// sshKeyscan is ssh-keyscan (a var for tests).
var sshKeyscan = func(host string, port int) (string, error) {
	return Run("ssh-keyscan", "-T", "10", "-p", strconv.Itoa(port), "-t", "ed25519,ecdsa,rsa", host)
}

// ownSSHKey makes this server's SSH key if it has none and returns its public half.
func ownSSHKey() (string, error) {
	priv := filepath.Join(sshDir, "id_ed25519")
	if _, err := os.Stat(priv); err != nil {
		os.MkdirAll(sshDir, 0o700)
		id := cmp.Or(LoadBackupConfig().ServerID, config.Load().SSHHost, "server")
		if out, err := Run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "nook@"+id, "-f", priv); err != nil {
			return "", fmt.Errorf("making this server's SSH key: %s", strings.TrimSpace(out))
		}
	}
	b, err := os.ReadFile(priv + ".pub")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// firstLogin readies the login you gave: an askpass script for a password, or the key in a 0600 file.
func firstLogin(work string, l SetupLogin) (sshAuth, error) {
	if l.Password != "" {
		p := filepath.Join(work, "askpass")
		if err := os.WriteFile(p, []byte("#!/bin/sh\nprintf '%s\\n' \"$NOOK_SSH_PASSWORD\"\n"), 0o700); err != nil {
			return sshAuth{}, err
		}
		return sshAuth{password: l.Password, askpass: p}, nil
	}
	k := strings.TrimSpace(strings.ReplaceAll(l.Key, "\r\n", "\n")) + "\n"
	p := filepath.Join(work, "key")
	if err := os.WriteFile(p, []byte(k), 0o600); err != nil {
		return sshAuth{}, err
	}
	if out, err := RunInput("", "ssh-keygen", "-y", "-P", "", "-f", p); err != nil {
		if strings.Contains(out, "passphrase") || strings.Contains(out, "incorrect") {
			return sshAuth{}, errors.New("that key has a passphrase: give one without, or the password")
		}
		return sshAuth{}, errors.New("that isn't a private key ssh can read (paste the whole file, from -----BEGIN to -----END)")
	}
	return sshAuth{key: p}, nil
}

// sshRun runs cmd on the server and returns its output; with live set, the output also goes there as it comes.
// A var for tests.
var sshRun = func(t SetupTarget, knownHosts string, a sshAuth, cmd string, live io.Writer) (string, error) {
	args := []string{"-p", strconv.Itoa(t.Port),
		"-o", "UserKnownHostsFile=" + knownHosts, "-o", "GlobalKnownHostsFile=/dev/null", "-o", "StrictHostKeyChecking=yes",
		"-o", "ConnectTimeout=15", "-o", "ServerAliveInterval=30", "-o", "ServerAliveCountMax=6", "-o", "LogLevel=ERROR",
		"-o", "ControlMaster=no", "-F", "/dev/null"}
	env := append(os.Environ(), "LC_ALL=C")
	if a.password != "" {
		args = append(args, "-o", "PubkeyAuthentication=no", "-o", "PreferredAuthentications=password,keyboard-interactive", "-o", "NumberOfPasswordPrompts=1")
		env = append(env, "SSH_ASKPASS="+a.askpass, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=none", "NOOK_SSH_PASSWORD="+a.password)
	} else {
		args = append(args, "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "PasswordAuthentication=no", "-i", a.key)
	}
	args = append(args, t.User+"@"+t.Host, cmd)
	c := exec.Command("ssh", args...)
	c.Env = env
	c.Stdin = nil
	var buf strings.Builder
	var out io.Writer = &buf
	if live != nil {
		out = io.MultiWriter(&buf, live)
	}
	c.Stdout, c.Stderr = out, out
	err := c.Run()
	return buf.String(), err
}

// sshError is the useful end of a failed ssh's output.
func sshError(out string, err error) string {
	sc := bufio.NewScanner(strings.NewReader(out))
	var last []string
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" {
			last = append(last, l)
		}
	}
	if len(last) > 3 {
		last = last[len(last)-3:]
	}
	msg := strings.Join(last, " / ")
	switch {
	case strings.Contains(msg, "Permission denied"):
		return "the server refused that login (wrong password or key, or that user can't log in over SSH)"
	case strings.Contains(msg, "Host key verification failed"), strings.Contains(msg, "REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return "the server's host key doesn't match the one you checked"
	}
	return cmp.Or(msg, err.Error())
}

// shellQuote quotes s for sh.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// sshdDropIn turns password logins off. Debian reads sshd_config.d/*.conf before the rest, and the first value
// of a setting wins, so this beats a cloud image's 50-cloud-init.conf.
const sshdDropIn = `# Written by nook when it set this server up: keys only.
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin prohibit-password
`

func secureSSH(j *SetupJob, kh string, key sshAuth, sudo string, loggedInWithKey bool) error {
	t := j.SetupTarget
	if pk := j.SSH.PublicKey; pk != "" {
		q := shellQuote(pk)
		add := "umask 077; mkdir -p ~/.ssh && touch ~/.ssh/authorized_keys && (grep -qxF " + q + " ~/.ssh/authorized_keys || printf '%s\\n' " + q + " >> ~/.ssh/authorized_keys)"
		if out, err := sshRun(t, kh, key, add, nil); err != nil {
			return fmt.Errorf("adding your key: %s", sshError(out, err))
		}
		w := strings.Fields(pk)
		j.line(fmt.Sprintf("added your %s key%s to %s's authorized_keys", w[0], map[bool]string{true: " (" + strings.Join(w[2:], " ") + ")", false: ""}[len(w) > 2], t.User))
	}
	if !j.SSH.NoPassword {
		return nil
	}
	if j.SSH.PublicKey == "" && !loggedInWithKey {
		return errors.New("not turning password logins off: there'd be no key of yours to log in with")
	}
	conf := "/etc/ssh/sshd_config.d/00-nook.conf"
	cmd := sudo + "sh -c " + shellQuote("mkdir -p /etc/ssh/sshd_config.d && printf '%s' "+shellQuote(sshdDropIn)+" > "+conf+".new && "+
		"(grep -qiE '^[[:space:]]*Include[[:space:]]+/etc/ssh/sshd_config.d' /etc/ssh/sshd_config || { rm -f "+conf+".new; echo 'sshd_config does not include sshd_config.d'; exit 3; }) && "+
		"mv "+conf+".new "+conf+" && sshd -t && (systemctl reload ssh || systemctl reload sshd) && "+
		"sshd -T 2>/dev/null | grep -i '^passwordauthentication'")
	out, err := sshRun(t, kh, key, cmd, nil)
	if err != nil {
		sshRun(t, kh, key, sudo+"rm -f "+conf, nil) // never leave a config sshd won't take
		return fmt.Errorf("turning password logins off: %s", sshError(out, err))
	}
	if !strings.Contains(strings.ToLower(out), "passwordauthentication no") {
		return fmt.Errorf("wrote %s, but sshd still allows passwords (%s): check the other files in /etc/ssh/sshd_config.d", conf, strings.TrimSpace(out))
	}
	j.line("password logins are off: SSH takes keys only (" + conf + ")")
	return nil
}

// keepHost records a server this one's key was left on: its host key lines in /etc/nook/ssh/known_hosts (any
// earlier lines for it replaced) and where, in /etc/nook/ssh/kept.json.
func keepHost(t SetupTarget, kh string) error {
	b, err := os.ReadFile(kh)
	if err != nil {
		return err
	}
	name := t.Host
	if t.Port != 22 {
		name = "[" + t.Host + "]:" + strconv.Itoa(t.Port)
	}
	all := filepath.Join(sshDir, "known_hosts")
	var keep []string
	if old, err := os.ReadFile(all); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(string(old)), "\n") {
			if f := strings.Fields(l); len(f) > 0 && f[0] != name {
				keep = append(keep, l)
			}
		}
	}
	keep = append(keep, strings.Split(strings.TrimSpace(string(b)), "\n")...)
	if err := config.WriteAtomic(all, []byte(strings.Join(keep, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	var kept []SetupTarget
	if old, err := os.ReadFile(filepath.Join(sshDir, "kept.json")); err == nil {
		json.Unmarshal(old, &kept)
	}
	kept = append(slices.DeleteFunc(kept, func(k SetupTarget) bool { return k.Host == t.Host && k.Port == t.Port }), t)
	out, _ := json.MarshalIndent(kept, "", "  ")
	return config.WriteAtomic(filepath.Join(sshDir, "kept.json"), out, 0o600)
}
