package core

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"github.com/sparkstonepdx/nook/internal/rpc"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeServer stands in for the new server: a real host key for the scan, and answers to the commands setup sends.
type fakeServer struct {
	line, fingerprint string
	os, uid, sudo     string
	sshdT             string
	noNook            bool   // the install leaves no nook-admin
	code              string // its link code, if not the address's
	codeFails         int    // link code fails this many times first
	cmds              []string
	auths             []sshAuth
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, "host")).CombinedOutput(); err != nil {
		t.Skipf("ssh-keygen: %s", out)
	}
	pub, _ := os.ReadFile(filepath.Join(dir, "host.pub"))
	w := strings.Fields(string(pub))
	f := &fakeServer{line: "203.0.113.7 " + w[0] + " " + w[1], os: "debian 12", uid: "0", sshdT: "passwordauthentication no\n"}
	out, _ := RunInput(f.line+"\n", "ssh-keygen", "-lf", "-")
	f.fingerprint = strings.Fields(out)[1]

	oldScan, oldRun, oldDir, oldFile, oldScript := sshKeyscan, sshRun, sshDir, setupFile, setupScript
	sshDir = filepath.Join(t.TempDir(), "ssh")
	state := filepath.Join(t.TempDir(), "server-setup.json")
	setupFile = func() string { return state }
	setupScript = "echo installing nook"
	sshKeyscan = func(host string, port int) (string, error) { return "# " + host + " SSH-2.0\n" + f.line + "\n", nil }
	sshRun = func(_ SetupTarget, kh string, a sshAuth, cmd string, live io.Writer) (string, error) {
		f.cmds = append(f.cmds, cmd)
		f.auths = append(f.auths, a)
		if b, _ := os.ReadFile(kh); !strings.Contains(string(b), f.line) {
			t.Errorf("ran %q without the checked host key in known_hosts", cmd)
		}
		var out string
		switch {
		case strings.Contains(cmd, "os-release"):
			out = "os=" + f.os + "\nuid=" + f.uid + "\n" + f.sudo
		case strings.Contains(cmd, "nook-admin link code") && f.codeFails > 0:
			f.codeFails--
			return "the certificate at 203.0.113.7:8443 isn't made yet", errors.New("exit status 1")
		case strings.Contains(cmd, "nook-admin link code") && f.code != "":
			out = "On the other server, within 24 hours: …\n\n  " + f.code + "\n"
		case strings.Contains(cmd, "nook-admin link code"):
			out = "On the other server, within 24 hours: …\n\n  nooklink_admin2.example.com/" + strings.Repeat("b", 43) + "\n\nor run …\n"
		case strings.Contains(cmd, "nook-admin invite"):
			out = "https://admin2.example.com/invite?t=dom\nhttps://203.0.113.7:8443/invite?t=abc   (self-signed; accept the warning)\n"
			if !f.ran("dashboard-host") {
				out = "https://203.0.113.7:8443/invite?t=abc\n"
			}
		case strings.Contains(cmd, "command -v nook-admin"):
			if f.noNook {
				return "", errors.New("exit status 1")
			}
			out = "/usr/local/bin/nook-admin\n"
		case strings.Contains(cmd, "00-nook.conf"):
			out = f.sshdT
		case strings.Contains(cmd, "echo installing"):
			out = "==> packages\n==> nook-admin\n"
		}
		if live != nil {
			io.WriteString(live, out)
		}
		return out, nil
	}
	t.Cleanup(func() {
		sshKeyscan, sshRun, sshDir, setupFile, setupScript = oldScan, oldRun, oldDir, oldFile, oldScript
	})
	return f
}

func (f *fakeServer) ran(s string) bool {
	for _, c := range f.cmds {
		if strings.Contains(c, s) {
			return true
		}
	}
	return false
}

func TestSetupTargetCheck(t *testing.T) {
	good, err := SetupTarget{Host: " [2001:db8::1] "}.check()
	if err != nil || good.Host != "2001:db8::1" || good.Port != 22 || good.User != "root" {
		t.Fatalf("%+v %v", good, err)
	}
	for _, bad := range []SetupTarget{{Host: "a b"}, {Host: "-oProxyCommand=x"}, {Host: "x.example", Port: 70000}, {Host: "x.example", User: "-l"}} {
		if _, err := bad.check(); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}

func TestScanHostKeys(t *testing.T) {
	f := newFakeServer(t)
	keys, err := ScanHostKeys(SetupTarget{Host: "203.0.113.7"})
	if err != nil || len(keys) != 1 || keys[0].Fingerprint != f.fingerprint || keys[0].Type != "ED25519" {
		t.Fatalf("%+v %v", keys, err)
	}
	sshKeyscan = func(string, int) (string, error) { return "", nil }
	if _, err := ScanHostKeys(SetupTarget{Host: "203.0.113.7"}); err == nil || !strings.Contains(err.Error(), "couldn't reach") {
		t.Fatalf("no keys: %v", err)
	}
}

func TestSetupInstall(t *testing.T) {
	f := newFakeServer(t)
	j := &SetupJob{SetupTarget: SetupTarget{Host: "203.0.113.7", Port: 22, User: "root"}, Fingerprint: f.fingerprint}
	if err := New(io.Discard).runSetup(j, SetupLogin{Password: "hunter2hunter2"}); err != nil {
		t.Fatal(err)
	}
	if j.Invite != "https://203.0.113.7:8443/invite?t=abc" {
		t.Fatalf("invite %q", j.Invite)
	}
	if len(f.auths) < 3 || f.auths[0].password != "hunter2hunter2" || f.auths[1].key == "" || f.auths[1].password != "" {
		t.Fatalf("the password is for the first login only: %+v", f.auths)
	}
	pub, _ := os.ReadFile(filepath.Join(sshDir, "id_ed25519.pub"))
	if !strings.Contains(f.cmds[0], strings.TrimSpace(string(pub))) || !f.ran("echo installing nook") {
		t.Fatalf("commands: %q", f.cmds)
	}
	if last := f.cmds[len(f.cmds)-1]; !strings.Contains(last, "grep -vxF") {
		t.Fatalf("the key wasn't taken back out at the end: %q", last)
	}
	if !strings.Contains(strings.Join(j.Log, "\n"), "==> nook-admin") {
		t.Fatalf("install output missing from the log: %q", j.Log)
	}
	b, _ := os.ReadFile(setupFile())
	if strings.Contains(string(b), "hunter2") {
		t.Fatal("the password was written down")
	}
}

func TestSetupRefusals(t *testing.T) {
	f := newFakeServer(t)
	target := SetupTarget{Host: "203.0.113.7", Port: 22, User: "root"}

	j := &SetupJob{SetupTarget: target, Fingerprint: "SHA256:" + strings.Repeat("A", 43)}
	if err := New(io.Discard).runSetup(j, SetupLogin{Password: "x"}); err == nil || !strings.Contains(err.Error(), "isn't the one you checked") {
		t.Fatalf("a different host key: %v", err)
	}
	if len(f.cmds) != 0 {
		t.Fatalf("logged in to a server with the wrong host key: %q", f.cmds)
	}

	f.os = "ubuntu 24.04"
	j = &SetupJob{SetupTarget: target, Fingerprint: f.fingerprint}
	if err := New(io.Discard).runSetup(j, SetupLogin{Password: "x"}); err == nil || !strings.Contains(err.Error(), "needs Debian") {
		t.Fatalf("not Debian: %v", err)
	}
	if f.ran("echo installing") || !strings.Contains(f.cmds[len(f.cmds)-1], "grep -vxF") {
		t.Fatalf("installed anyway, or left the key: %q", f.cmds)
	}

	f.os, f.uid, f.cmds = "debian 13", "1000", nil
	j = &SetupJob{SetupTarget: SetupTarget{Host: "203.0.113.7", Port: 22, User: "admin"}, Fingerprint: f.fingerprint}
	if err := New(io.Discard).runSetup(j, SetupLogin{Password: "x"}); err == nil || !strings.Contains(err.Error(), "passwordless sudo") {
		t.Fatalf("no sudo: %v", err)
	}
	f.sudo, f.cmds = "sudo=yes", nil
	if err := New(io.Discard).runSetup(j, SetupLogin{Password: "x"}); err != nil {
		t.Fatal(err)
	}
	if !f.ran("sudo -n sh -c 'echo installing nook'") || !f.ran("sudo -n nook-admin invite") {
		t.Fatalf("sudo: %q", f.cmds)
	}
}

func TestSetupKeyLogin(t *testing.T) {
	newFakeServer(t)
	work := t.TempDir()
	if _, err := firstLogin(work, SetupLogin{Key: "not a key"}); err == nil {
		t.Fatal("junk accepted as a key")
	}
	dir := t.TempDir()
	exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "secret", "-f", filepath.Join(dir, "locked")).Run()
	locked, _ := os.ReadFile(filepath.Join(dir, "locked"))
	if _, err := firstLogin(work, SetupLogin{Key: string(locked)}); err == nil || !strings.Contains(err.Error(), "passphrase") {
		t.Fatalf("a key with a passphrase: %v", err)
	}
	exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, "open")).Run()
	open, _ := os.ReadFile(filepath.Join(dir, "open"))
	a, err := firstLogin(work, SetupLogin{Key: strings.ReplaceAll(string(open), "\n", "\r\n")})
	if err != nil || a.key == "" {
		t.Fatalf("%+v %v", a, err)
	}
	if st, _ := os.Stat(a.key); st.Mode().Perm() != 0o600 {
		t.Fatalf("key file is %v", st.Mode())
	}
}

func TestCheckPublicKey(t *testing.T) {
	dir := t.TempDir()
	exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "adam@laptop", "-f", filepath.Join(dir, "k")).Run()
	pub, _ := os.ReadFile(filepath.Join(dir, "k.pub"))
	priv, _ := os.ReadFile(filepath.Join(dir, "k"))
	if got, err := checkPublicKey(" " + string(pub) + "\n"); err != nil || !strings.HasSuffix(got, "adam@laptop") {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := checkPublicKey(string(priv)); err == nil || !strings.Contains(err.Error(), "private key") {
		t.Fatalf("a private key: %v", err)
	}
	for _, bad := range []string{"ssh-ed25519 notbase64", "hello", string(pub) + "\n" + string(pub)} {
		if _, err := checkPublicKey(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

func TestSetupSecure(t *testing.T) {
	f := newFakeServer(t)
	dir := t.TempDir()
	exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "adam@laptop", "-f", filepath.Join(dir, "k")).Run()
	pub, _ := os.ReadFile(filepath.Join(dir, "k.pub"))
	pk, _ := checkPublicKey(string(pub))
	target := SetupTarget{Host: "203.0.113.7", Port: 22, User: "root"}

	j := &SetupJob{SetupTarget: target, Fingerprint: f.fingerprint, SSH: SetupSSH{PublicKey: pk, NoPassword: true}}
	if err := New(io.Discard).runSetup(j, SetupLogin{Password: "x"}); err != nil {
		t.Fatal(err)
	}
	if !f.ran("grep -qxF '"+pk+"'") || !f.ran("PasswordAuthentication no") || !f.ran("sshd -t") {
		t.Fatalf("commands: %q", f.cmds)
	}
	if !strings.Contains(strings.Join(j.Log, "\n"), "password logins are off") {
		t.Fatalf("log: %q", j.Log)
	}

	// sshd still taking passwords (another file wins) is an error, not a quiet success
	f.sshdT, f.cmds = "passwordauthentication yes\n", nil
	j = &SetupJob{SetupTarget: target, Fingerprint: f.fingerprint, SSH: SetupSSH{PublicKey: pk, NoPassword: true}}
	if err := New(io.Discard).runSetup(j, SetupLogin{Password: "x"}); err == nil || !strings.Contains(err.Error(), "still allows passwords") {
		t.Fatalf("passwords still on: %v", err)
	}

	// no key to fall back on: refused before anything
	if err := New(io.Discard).SetupServer(target, f.fingerprint, SetupLogin{Password: "x"}, SetupSSH{NoPassword: true}, SetupThen{}); err == nil || !strings.Contains(err.Error(), "needs a key") {
		t.Fatalf("no key: %v", err)
	}
}

func TestSetupKeepKey(t *testing.T) {
	f := newFakeServer(t)
	target := SetupTarget{Host: "203.0.113.7", Port: 2222, User: "root"}
	j := &SetupJob{SetupTarget: target, Fingerprint: f.fingerprint, SSH: SetupSSH{KeepKey: true}}
	if err := New(io.Discard).runSetup(j, SetupLogin{Password: "x"}); err != nil {
		t.Fatal(err)
	}
	if f.ran("grep -vxF") {
		t.Fatal("the key was taken out though it was to be kept")
	}
	kh, _ := os.ReadFile(filepath.Join(sshDir, "known_hosts"))
	if !strings.Contains(string(kh), f.line) {
		t.Fatalf("known_hosts: %q", kh)
	}
	kept, _ := os.ReadFile(filepath.Join(sshDir, "kept.json"))
	if !strings.Contains(string(kept), "2222") {
		t.Fatalf("kept.json: %s", kept)
	}

	// a setup that fails takes it out anyway
	f.os, f.cmds = "ubuntu 24.04", nil
	j = &SetupJob{SetupTarget: target, Fingerprint: f.fingerprint, SSH: SetupSSH{KeepKey: true}}
	New(io.Discard).runSetup(j, SetupLogin{Password: "x"})
	if !f.ran("grep -vxF") {
		t.Fatal("a failed setup left the key")
	}
}

func TestSetupInstallLeftNothing(t *testing.T) {
	f := newFakeServer(t)
	f.noNook = true
	j := &SetupJob{SetupTarget: SetupTarget{Host: "203.0.113.7", Port: 22, User: "root"}, Fingerprint: f.fingerprint, SSH: SetupSSH{PublicKey: "", NoPassword: false}}
	err := New(io.Discard).runSetup(j, SetupLogin{Password: "x"})
	if err == nil || !strings.Contains(err.Error(), "left no nook-admin") {
		t.Fatalf("%v", err)
	}
	if f.ran("nook-admin invite") {
		t.Fatal("went on to the first login anyway")
	}
	if j.Step != SetupInstall {
		t.Fatalf("the page would mark %q as the step that failed", j.Step)
	}
}

func TestSetupScriptFetchers(t *testing.T) {
	// wget when there's no curl: the script it fetches is run
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "wget"), []byte("#!/bin/sh\n# wget -q -O FILE URL\necho 'echo ran-it' > \"$3\"\n"), 0o755)
	os.WriteFile(filepath.Join(dir, "apt-get"), []byte("#!/bin/sh\necho apt-get-called; exit 1\n"), 0o755)
	cmd := exec.Command("/bin/sh", "-c", setupScript)
	cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "HOME=" + dir}
	if _, err := exec.LookPath("curl"); err == nil {
		// hide the system's curl: only this test's tools and the basics
		bin := t.TempDir()
		for _, tool := range []string{"mktemp", "rm", "sh"} {
			for _, d := range []string{"/usr/bin", "/bin"} {
				if _, err := os.Stat(filepath.Join(d, tool)); err == nil {
					os.Symlink(filepath.Join(d, tool), filepath.Join(bin, tool))
					break
				}
			}
		}
		cmd.Env = []string{"PATH=" + dir + ":" + bin, "HOME=" + dir}
	}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ran-it") || strings.Contains(string(out), "apt-get-called") {
		t.Fatalf("with wget: %v %s", err, out)
	}
}

func TestSetupScriptStopsWithoutCurl(t *testing.T) {
	// the real script, with curl missing and apt-get failing: it must fail, not "succeed" on an empty pipe
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "apt-get"), []byte("#!/bin/sh\nexit 100\n"), 0o755)
	cmd := exec.Command("/bin/sh", "-c", setupScript)
	cmd.Env = []string{"PATH=" + dir + ":/usr/bin/nonexistent", "HOME=" + dir}
	cmd.Path = "/bin/sh"
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("succeeded without curl: %s", out)
	}
}

func TestSetupAddressAndLink(t *testing.T) {
	me := linkTest(t)
	f := newFakeServer(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(LinkSelf{ID: "new-1", Name: "admin2.example.com", URL: "https://admin2.example.com", Pub: me.Pub, Kind: LinkSame})
	}))
	defer srv.Close()
	linkBase = func(string) string { return srv.URL }
	linkClient = srv.Client()
	oldReady, oldWait, oldEvery := linkReady, linkWait, linkEvery
	tries := 0
	linkReady = func(string) error {
		tries++
		if tries < 3 {
			return errors.New("no certificate yet")
		}
		return nil
	}
	linkWait, linkEvery = time.Second, time.Millisecond
	t.Cleanup(func() { linkReady, linkWait, linkEvery = oldReady, oldWait, oldEvery })

	j := &SetupJob{SetupTarget: SetupTarget{Host: "203.0.113.7", Port: 22, User: "root"}, Fingerprint: f.fingerprint, Address: "admin2.example.com", Link: true}
	if err := New(io.Discard).runSetup(j, SetupLogin{Password: "x"}); err != nil {
		t.Fatal(err)
	}
	if !f.ran("nook-admin dashboard-host 'admin2.example.com'") || tries != 3 || !j.Linked {
		t.Fatalf("address set %v, tries %d, linked %v: %q", f.ran("dashboard-host"), tries, j.Linked, f.cmds)
	}
	if l, ok := FindLink("new-1"); !ok || l.Kind != LinkSame {
		t.Fatalf("link %+v", l)
	}
	if j.Invite != "https://admin2.example.com/invite?t=dom" {
		t.Fatalf("invite %q: the address's should come first", j.Invite)
	}

	// never answering: a clear error, and no link
	linkReady = func(string) error { return errors.New("x509: certificate is not valid") }
	f.cmds = nil
	j = &SetupJob{SetupTarget: SetupTarget{Host: "203.0.113.7", Port: 22, User: "root"}, Fingerprint: f.fingerprint, Address: "admin3.example.com", Link: true}
	if err := New(io.Discard).runSetup(j, SetupLogin{Password: "x"}); err == nil || !strings.Contains(err.Error(), "didn't answer with a certificate") {
		t.Fatalf("%v", err)
	}
}

// No address: it links at its IP, trusting the certificate authority whose fingerprint came over SSH.
func TestSetupLinkAtIP(t *testing.T) {
	me := linkTest(t)
	f := newFakeServer(t)
	var ca string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/link/ca" {
			io.WriteString(w, ca)
			return
		}
		json.NewEncoder(w).Encode(LinkSelf{ID: "new-2", Name: "203.0.113.7:8443", URL: "https://203.0.113.7:8443", Pub: me.Pub, CA: ca, Kind: LinkSame})
	}))
	defer srv.Close()
	ca = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	sum, _ := caSum(ca)
	f.code, f.codeFails = "nooklink_203.0.113.7:8443/"+strings.Repeat("b", 43)+"/"+sum, 2
	linkBase = func(string) string { return srv.URL }
	linkInsecure = srv.Client()
	oldReady, oldWait, oldEvery := linkReady, linkWait, linkEvery
	linkReady = func(string) error { t.Error("waited for a certificate at an address it doesn't have"); return nil }
	linkWait, linkEvery = time.Second, time.Millisecond
	t.Cleanup(func() { linkReady, linkWait, linkEvery, linkInsecure = oldReady, oldWait, oldEvery, nil })

	j := &SetupJob{SetupTarget: SetupTarget{Host: "203.0.113.7", Port: 22, User: "root"}, Fingerprint: f.fingerprint, Link: true}
	if err := New(io.Discard).runSetup(j, SetupLogin{Password: "x"}); err != nil {
		t.Fatal(err)
	}
	if l, ok := FindLink("new-2"); !ok || !j.Linked || l.CA != ca || l.Name != "203.0.113.7:8443" {
		t.Fatalf("link %+v, linked %v", l, j.Linked)
	}
}

func TestSetupLinkChecks(t *testing.T) {
	f := newFakeServer(t)
	old := pointsAt
	t.Cleanup(func() { pointsAt = old })
	pointsAt = func(name, host string) error { return errors.New(name + " points elsewhere") }
	tg := SetupTarget{Host: "203.0.113.7"}
	if err := New(io.Discard).SetupServer(tg, f.fingerprint, SetupLogin{Password: "x"}, SetupSSH{}, SetupThen{Address: "admin2.example.com"}); err == nil || !strings.Contains(err.Error(), "points elsewhere") {
		t.Fatalf("dns: %v", err)
	}
	pointsAt = func(string, string) error { return nil }
	oldSelf := linkSelf
	t.Cleanup(func() { linkSelf = oldSelf })
	linkSelf = func() (LinkSelf, error) { return LinkSelf{}, errors.New("set the dashboard's address first") }
	if err := New(io.Discard).SetupServer(tg, f.fingerprint, SetupLogin{Password: "x"}, SetupSSH{}, SetupThen{Link: true}); err == nil || !strings.Contains(err.Error(), "dashboard's address") {
		t.Fatalf("this server unreachable: %v", err)
	}
}

func TestSetupAddsDNS(t *testing.T) {
	f := newFakeServer(t)
	oldCF, oldC, oldE, oldP, oldW, oldE2 := cfDo, certsFile, dnsEnvFile, pointsAt, linkWait, linkEvery
	t.Cleanup(func() {
		cfDo, certsFile, dnsEnvFile, pointsAt, linkWait, linkEvery = oldCF, oldC, oldE, oldP, oldW, oldE2
	})
	dir := t.TempDir()
	certsFile, dnsEnvFile = filepath.Join(dir, "certs.json"), filepath.Join(dir, "dns.env")
	os.WriteFile(certsFile, []byte(`{"wildcards":[{"domain":"example.com","provider":"cloudflare","env":"NOOK_DNS_1"}]}`), 0o600)
	os.WriteFile(dnsEnvFile, []byte("NOOK_DNS_1=cf-token\n"), 0o600)
	var order []string
	cfDo = func(token, method, path string, body any) (map[string]any, error) {
		if strings.HasPrefix(path, "/zones?name=") {
			return map[string]any{"result": []any{map[string]any{"id": "Z1"}}}, nil
		}
		if method == "POST" {
			order = append(order, "record")
		}
		return map[string]any{"result": []any{}}, nil
	}
	resolved := 0
	pointsAt = func(string, string) error {
		resolved++
		if resolved < 3 {
			return errors.New("not yet")
		}
		return nil
	}
	linkWait, linkEvery = time.Second, time.Millisecond
	j := &SetupJob{SetupTarget: SetupTarget{Host: "203.0.113.7", Port: 22, User: "root"}, Fingerprint: f.fingerprint, Address: "server-2.admin.example.com", DNS: true}
	if err := New(io.Discard).runSetup(j, SetupLogin{Password: "x"}); err != nil {
		t.Fatal(err)
	}
	if len(order) != 1 || len(f.cmds) == 0 || resolved != 3 || !f.ran("dashboard-host 'server-2.admin.example.com'") {
		t.Fatalf("record %v, resolved %d, cmds %q", order, resolved, f.cmds)
	}
	if !strings.Contains(strings.Join(j.Log, "\n"), "added A server-2.admin.example.com 203.0.113.7") {
		t.Fatalf("log %q", j.Log)
	}
}

// Its own domain: both records first, then over the link its default domain, the Caddy plugin, the wildcard
// certificate with this server's token, and its own records.
func TestSetupOwnDomain(t *testing.T) {
	me := linkTest(t)
	f := newFakeServer(t)
	oldCF, oldC, oldE, oldP, oldW, oldE2, oldR := cfDo, certsFile, dnsEnvFile, pointsAt, linkWait, linkEvery, linkReady
	t.Cleanup(func() {
		cfDo, certsFile, dnsEnvFile, pointsAt, linkWait, linkEvery, linkReady = oldCF, oldC, oldE, oldP, oldW, oldE2, oldR
	})
	dir := t.TempDir()
	certsFile, dnsEnvFile = filepath.Join(dir, "certs.json"), filepath.Join(dir, "dns.env")
	os.WriteFile(certsFile, []byte(`{"wildcards":[{"domain":"example.com","provider":"cloudflare","env":"NOOK_DNS_1"}]}`), 0o600)
	os.WriteFile(dnsEnvFile, []byte("NOOK_DNS_1=cf-token\n"), 0o600)
	var records []string
	cfDo = func(token, method, path string, body any) (map[string]any, error) {
		if strings.HasPrefix(path, "/zones?name=") {
			return map[string]any{"result": []any{map[string]any{"id": "Z1"}}}, nil
		}
		if method == "POST" {
			records = append(records, fmt.Sprint(body.(map[string]any)["name"]))
		}
		return map[string]any{"result": []any{}}, nil
	}
	pointsAt = func(string, string) error { return nil }
	linkReady = func(string) error { return nil }
	linkWait, linkEvery = time.Second, time.Millisecond
	var ops []string
	var token string
	plugin, restarting := false, 0 // the new server's Caddy: has the plugin; requests still lost to its restart
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/link/rpc" {
			var req rpc.Request
			json.NewDecoder(r.Body).Decode(&req)
			ops = append(ops, req.Op)
			if restarting > 0 { // Caddy restarting: the connection goes, as with a GOAWAY
				restarting--
				hj, _ := w.(http.Hijacker)
				c, _, _ := hj.Hijack()
				c.Close()
				return
			}
			switch req.Op {
			case "certSet":
				token = req.Params["token"]
			case "certs":
				v, _ := json.Marshal(CertsView{Caddy: CaddyInfo{Modules: map[string]bool{"cloudflare": plugin}}})
				json.NewEncoder(w).Encode(rpc.Response{OK: true, Data: v})
				return
			case "caddyPlugin": // the binary swaps and Caddy restarts under this very request
				plugin, restarting = true, 3
				hj, _ := w.(http.Hijacker)
				c, _, _ := hj.Hijack()
				c.Close()
				return
			}
			json.NewEncoder(w).Encode(rpc.Response{OK: true})
			return
		}
		json.NewEncoder(w).Encode(LinkSelf{ID: "new-3", Name: "admin2.example.com", URL: "https://admin2.example.com", Pub: me.Pub, Kind: LinkSame})
	}))
	defer srv.Close()
	linkBase = func(string) string { return srv.URL }
	linkClient = srv.Client()

	h := New(io.Discard)
	tg := SetupTarget{Host: "203.0.113.7"}
	if err := h.SetupServer(tg, f.fingerprint, SetupLogin{Password: "x"}, SetupSSH{}, SetupThen{Address: "admin2.example.com", DNS: true, Own: true}); err == nil || !strings.Contains(err.Error(), "needs") {
		t.Fatalf("own without the link: %v", err)
	}
	j := &SetupJob{SetupTarget: SetupTarget{Host: "203.0.113.7", Port: 22, User: "root"}, Fingerprint: f.fingerprint, Address: "admin2.example.com", DNS: true, Link: true, Own: true}
	if err := h.runSetup(j, SetupLogin{Password: "x"}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(records, " ") != "admin2.example.com *.admin2.example.com" {
		t.Fatalf("records %v", records)
	}
	// the plugin's restart lost its answer and 3 more requests: it waited, saw the plugin, and went on
	if strings.Join(ops, " ") != "setDefaultDomain certs caddyPlugin certs certs certs certs certSet ownDNSSet" || token != "cf-token" {
		t.Fatalf("ops %v, token %q", ops, token)
	}
	// with the plugin there already, it's left alone
	ops = nil
	j = &SetupJob{Address: "admin2.example.com", Own: true, linkID: "new-3"}
	if err := setupOwn(j); err != nil {
		t.Fatal(err)
	}
	if strings.Join(ops, " ") != "setDefaultDomain certs certSet ownDNSSet" {
		t.Fatalf("plugin already there: %v", ops)
	}
}
