package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/names"
	"github.com/sparkstonepdx/nook/internal/schedule"
)

// A site folder with an executable run is one of:
//
//	web      (default) a long-running HTTP server on $PORT, served at the site's hostname
//	service  long-running on $PORT with no hostname and no route: reachable only by what's allowed to
//	         reach it (bound apps, #12)
//	cron     run on a schedule (systemd timer); no port, no hostname
//
// and a site folder without run can be:
//
//	runtime  binaries other apps run as themselves (#42): published root-owned to /var/lib/nook/runtimes/APP/SITE,
//	         never run, never served; {"kind": "runtime", "provides": {"frankenphp": {"version": "1.4", "bin": "."}}}
//
// chosen by sites/SITE/nook.json: {"kind": "cron", "schedule": "*/15 * * * *", "timeout": 600}.
//
// A static site (no run) reads nook.json too, for {"cors": true} and "needs".

type Manifest struct {
	Kind     string                 `json:"kind"`
	Schedule string                 `json:"schedule,omitempty"`
	Timeout  int                    `json:"timeout,omitempty"`  // cron: seconds before a run is killed (default 3600, max 86400)
	Needs    []string               `json:"needs,omitempty"`    // services this site wants bound (#12)
	Provides map[string]ProvideSpec `json:"provides,omitempty"` // services: interfaces it implements
	Health   string                 `json:"health,omitempty"`   // web and service: a path that answers under 400 when it's working
	CORS     bool                   `json:"cors,omitempty"`     // static: any origin may read its files (Access-Control-Allow-Origin: *)
	GRPC     bool                   `json:"grpc,omitempty"`     // web: gRPC requests go to it over h2c (HTTP/2 without TLS), on the same $PORT
	Auth     string                 `json:"auth,omitempty"`     // web: "nook-token" lets in only requests with a deploy token from this server; "nook-login" also lets in dashboard users allowed on the app
	Open     []string               `json:"open,omitempty"`     // with auth: paths anyone may reach without a token, like "/v1/subscribe/*"
	// OwnTokens (with auth): a request whose Authorization isn't one of nook's tokens goes on to the app with it, for
	// the app to check its own tokens; without one, nook's login or token check stands as before.
	OwnTokens bool `json:"ownTokens,omitempty"`
	// Tokens (with auth): nook makes and checks tokens for this app, with scopes the app names (apptokens.go).
	Tokens   *TokenSpec   `json:"tokens,omitempty"`
	Listen   string       `json:"listen,omitempty"`  // "any": may listen on unprivileged ports outside nook's app range too (CI runners)
	Backup   *BackupSpec  `json:"backup,omitempty"`  // what a backup runs first, and leaves out (backup.go)
	Sandbox  *SandboxSpec `json:"sandbox,omitempty"` // {"syscalls": "strict"}: the system call filter (opt-in while it's tried app by app)
	Ports    []PublicPort `json:"ports,omitempty"`   // web and service: public ports it listens on itself, once granted (publicports.go)
	TLS      bool         `json:"tls,omitempty"`     // web: its hostname's certificate from Caddy, for TLS it serves itself (apptls.go)
	DNS      string       `json:"dns,omitempty"`     // web and service: a script printing the DNS records its port domains need (dns.go)
	Docs     string       `json:"docs,omitempty"`    // a Markdown file in the site folder: how to use the app, shown on the dashboard (appdocs.go)
	calendar string
}

// SandboxSpec is a site's nook.json "sandbox". Syscalls "strict" turns on the system call filter (#34): systemd's
// @system-service allowlist minus privileged and resource-setting calls. Opt-in, so it can be tried one app at a
// time before it becomes the default. The dashboard shows it.
type SandboxSpec struct {
	Syscalls string `json:"syscalls,omitempty"`
}

func (m Manifest) strict() bool { return m.Sandbox != nil && m.Sandbox.Syscalls == "strict" }

// readManifest reads sites/SITE/nook.json as the app user. No file means a web site.
func (u *AppUser) readManifest(site string) (Manifest, error) {
	m := Manifest{Kind: "web"}
	b, err := u.AsApp(16<<10, "internal-read-manifest", site)
	if err != nil {
		return m, fmt.Errorf("reading nook.json: %v", err)
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("nook.json: %v", err)
	}
	if err := checkServices(&m); err != nil {
		return m, err
	}
	if m.Health != "" && !healthPathRE.MatchString(m.Health) {
		return m, fmt.Errorf("nook.json: health must be a path like /healthz, not %q", m.Health)
	}
	if m.Auth != "" && m.Auth != "nook-token" && m.Auth != "nook-login" {
		return m, fmt.Errorf(`nook.json: auth can only be "nook-token" or "nook-login", not %q`, m.Auth)
	}
	if m.OwnTokens && m.Auth == "" {
		return m, fmt.Errorf(`nook.json: ownTokens goes with "auth"`)
	}
	if m.Tokens != nil {
		if m.Auth == "" {
			return m, fmt.Errorf(`nook.json: tokens goes with "auth"`)
		}
		if err := m.Tokens.check(); err != nil {
			return m, fmt.Errorf("nook.json: %v", err)
		}
	}
	if m.Sandbox != nil && m.Sandbox.Syscalls != "" && m.Sandbox.Syscalls != "strict" {
		return m, fmt.Errorf(`nook.json: sandbox.syscalls can only be "strict", not %q`, m.Sandbox.Syscalls)
	}
	if m.Listen != "" && m.Listen != "any" {
		return m, fmt.Errorf(`nook.json: listen can only be "any", not %q`, m.Listen)
	}
	if len(m.Open) > 0 && m.Auth == "" {
		return m, fmt.Errorf(`nook.json: open lists paths that skip the token check, so it needs "auth": "nook-token" or "nook-login"`)
	}
	if len(m.Open) > 20 {
		return m, fmt.Errorf("nook.json: at most 20 open paths")
	}
	for _, p := range m.Open {
		if !openPathRE.MatchString(p) {
			return m, fmt.Errorf("nook.json: open path %q should look like /v1/health or /v1/send/* (letters, digits, . _ ~ - /, and * only at the end)", p)
		}
	}
	if len(m.Ports) > 0 && m.Kind != "" && m.Kind != "web" && m.Kind != "service" {
		return m, fmt.Errorf("nook.json: ports are for web sites and services; a %s doesn't listen", m.Kind)
	}
	if len(m.Ports) > 10 {
		return m, fmt.Errorf("nook.json: at most 10 ports")
	}
	if m.DNS != "" && (!hookRE.MatchString(m.DNS) || strings.Contains(m.DNS, "..")) {
		return m, fmt.Errorf("nook.json: dns is a script in the site folder, like ./dns.sh, not %q", m.DNS)
	}
	if m.Docs != "" && !names.DocsPath(m.Docs) {
		return m, fmt.Errorf("nook.json: docs is a Markdown file in the site folder, like docs.md, not %q", m.Docs)
	}
	for _, p := range m.Ports {
		if p.Number < 1 || p.Number > 65535 {
			return m, fmt.Errorf("nook.json: %s isn't a port", p)
		}
	}
	if m.GRPC && m.Kind != "" && m.Kind != "web" {
		return m, fmt.Errorf("nook.json: grpc is for web sites; Caddy sends nothing to a %s", m.Kind)
	}
	if m.Auth != "" && m.Kind != "" && m.Kind != "web" {
		return m, fmt.Errorf("nook.json: auth is for web sites; a %s has no address to protect", m.Kind)
	}
	switch m.Kind {
	case "", "web":
		m.Kind = "web"
	case "service", "runtime":
	case "cron":
		cal, err := schedule.OnCalendar(m.Schedule)
		if err != nil {
			return m, err
		}
		if out, err := Run("systemd-analyze", "calendar", cal); err != nil && !strings.Contains(out, "not found") && !strings.Contains(err.Error(), "executable file not found") {
			return m, fmt.Errorf("schedule %q: %s", m.Schedule, lastLines(out, 1))
		}
		m.calendar = cal
		if m.Timeout <= 0 {
			m.Timeout = 3600
		}
		if m.Timeout > 86400 {
			m.Timeout = 86400
		}
	default:
		return m, fmt.Errorf("nook.json: kind must be web, service, cron or runtime, not %q", m.Kind)
	}
	return m, nil
}

var openPathRE = regexp.MustCompile(`^/[A-Za-z0-9._~/-]{0,200}\*?$`)

var healthPathRE = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()*+,;=:@%/?-]{0,199}$`)

func CronUnit(app, site string) string { return "nook-cron-" + app + "--" + site }

// writeCron writes the job's service and timer. Returns true when either changed. before runs ahead of a change.
func (h *Host) writeCron(u *AppUser, site string, m Manifest, before func()) (bool, error) {
	app := u.Name
	base := filepath.Join(config.UnitsDir, CronUnit(app, site))
	log := filepath.Join(config.LogDir, app, site+".log")
	svc := fmt.Sprintf(`[Unit]
Description=%[2]s (cron job of app %[1]s)
After=nook-firewall.service

[Service]
Type=oneshot
User=nook-%[1]s
Group=nook-%[1]s
Slice=nook-%[1]s.slice
WorkingDirectory=%[3]s/sites/%[2]s
ExecStart=%[3]s/sites/%[2]s/run
Environment=HOST=127.0.0.1 SITE=%[2]s%[8]s
%[4]sTimeoutStartSec=%[5]d
StandardOutput=append:%[6]s
StandardError=append:%[6]s
LimitFSIZE=2G
%[7]s`, app, site, u.Home, envLines(app, site), m.Timeout, log, sandbox(u.Home, app, "SocketBindDeny=any\n", m.strict()), runtimeEnv(app))
	timer := fmt.Sprintf(`[Unit]
Description=Schedule for %[2]s (cron job of app %[1]s)

[Timer]
OnCalendar=%[3]s
Persistent=true
AccuracySec=1s

[Install]
WantedBy=timers.target
`, app, site, m.calendar)
	a, err := writeIfChanged(base+".service", svc, before)
	if err != nil {
		return a, err
	}
	b, err := writeIfChanged(base+".timer", timer, before)
	return a || b, err
}

func writeIfChanged(path, text string, before func()) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && string(old) == text {
		return false, nil
	}
	before()
	return true, config.WriteAtomic(path, []byte(text), 0o644)
}

// stopCron removes the timer last, for the same reason as stopUnit the port.
func (h *Host) stopCron(app, site string) error {
	if err := errors.Join(systemdAnswers("disable", "--now", cronTimer(app, site)), systemdAnswers("stop", cronService(app, site))); err != nil {
		return err
	}
	dropSiteEnv(app, site)
	os.Remove(filepath.Join(config.UnitsDir, cronService(app, site)))
	os.Remove(filepath.Join(config.UnitsDir, cronTimer(app, site)))
	return nil
}

// CronJobs lists the app's cron jobs (by their timer files).
func CronJobs(app string) []string {
	files, _ := filepath.Glob(filepath.Join(config.UnitsDir, "nook-cron-"+app+"--*.timer"))
	var out []string
	for _, f := range files {
		out = append(out, strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "nook-cron-"+app+"--"), ".timer"))
	}
	return out
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
