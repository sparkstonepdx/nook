package core

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/sparkstonepdx/nook/internal/caddyfile"
	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/grants"
	"github.com/sparkstonepdx/nook/internal/names"
	"github.com/sparkstonepdx/nook/internal/publishing"
	"github.com/sparkstonepdx/nook/internal/token"
)

var (
	memRE  = regexp.MustCompile(`^\d+[KMG]$`)
	cpuRE  = regexp.MustCompile(`^\d+%$`)
	numRE  = regexp.MustCompile(`^\d+$`)
	repoRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

type CreateOpts struct{ Name, Memory, CPU, Tasks, Repo string }

// SetLimits changes an app's memory, CPU and task limits: the slice file for good, and the running slice
// at once, so nothing restarts. An empty value keeps the current one.
// normMemory and normCPU take what people type: 2g, 2 GB, 512mb, 1.5G; 50, 50 %.
func normMemory(s string) string {
	s = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
	s = strings.TrimSuffix(strings.TrimSuffix(s, "IB"), "B")
	if m := regexp.MustCompile(`^(\d+)\.(\d)([KMG])$`).FindStringSubmatch(s); m != nil { // 1.5G is 1536M
		whole, _ := strconv.Atoi(m[1])
		tenth, _ := strconv.Atoi(m[2])
		down := map[string]string{"G": "M", "M": "K"}[m[3]]
		if down != "" {
			return strconv.Itoa((whole*10+tenth)*1024/10) + down
		}
	}
	return s
}

// memoryHigh is the soft line, 90% of the hard limit: above it the kernel trims the app's cache and slows its
// allocations instead of killing it, which gives room (and a warning) before MemoryMax stops it. "" for no limit.
func memoryHigh(max string) string {
	if !memRE.MatchString(max) {
		return ""
	}
	n, _ := strconv.ParseUint(max[:len(max)-1], 10, 64)
	k := n * map[byte]uint64{'K': 1, 'M': 1024, 'G': 1024 * 1024}[max[len(max)-1]]
	return strconv.FormatUint(k*9/10, 10) + "K"
}

func sliceText(app, memory, cpu, tasks string) string {
	high := ""
	if h := memoryHigh(memory); h != "" {
		high = "MemoryHigh=" + h + "\n"
	}
	return fmt.Sprintf("[Unit]\nDescription=Resource limits for app %s\n\n[Slice]\nMemoryMax=%s\n%sCPUQuota=%s\nTasksMax=%s\n", app, memory, high, cpu, tasks)
}

// EnsureMemoryHigh gives every app made before MemoryHigh its soft line (run by install and update).
func (h *Host) EnsureMemoryHigh() {
	for _, a := range Apps() {
		b, err := os.ReadFile(filepath.Join(config.UnitsDir, "nook-"+a+".slice"))
		if err == nil && !strings.Contains(string(b), "MemoryHigh=") {
			if err := h.SetLimits(a, "", "", ""); err != nil {
				h.say("%s: %v", a, err)
			}
		}
	}
}

func normCPU(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	if numRE.MatchString(s) {
		return s + "%"
	}
	return s
}

func (h *Host) SetLimits(app, memory, cpu, tasks string) error {
	if err := notMoving(app); err != nil {
		return err
	}
	if _, err := LookupApp(app); err != nil {
		return err
	}
	memory, cpu, tasks = normMemory(memory), normCPU(cpu), strings.TrimSpace(tasks)
	if (memory != "" && !memRE.MatchString(memory)) || (cpu != "" && !cpuRE.MatchString(cpu)) || (tasks != "" && !numRE.MatchString(tasks)) {
		return fmt.Errorf("memory like 512M or 2G, cpu like 50%% (100%% is one core), tasks a number")
	}
	unlock, err := Lock()
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(config.UnitsDir, "nook-"+app+".slice")
	cur := map[string]string{"MemoryMax": h.S.MemoryMax, "CPUQuota": h.S.CPUQuota, "TasksMax": h.S.TasksMax}
	if b, err := os.ReadFile(path); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if k, v, ok := strings.Cut(l, "="); ok {
				if _, known := cur[k]; known {
					cur[k] = strings.TrimSpace(v)
				}
			}
		}
	}
	for k, v := range map[string]string{"MemoryMax": memory, "CPUQuota": cpu, "TasksMax": tasks} {
		if v != "" {
			cur[k] = v
		}
	}
	if err := config.WriteAtomic(path, []byte(sliceText(app, cur["MemoryMax"], cur["CPUQuota"], cur["TasksMax"])), 0o644); err != nil {
		return err
	}
	systemctl("daemon-reload")
	slice := "nook-" + app + ".slice"
	if out, err := Run("systemctl", "set-property", "--runtime", slice, "MemoryMax="+cur["MemoryMax"], "MemoryHigh="+cmp.Or(memoryHigh(cur["MemoryMax"]), "infinity"), "CPUQuota="+cur["CPUQuota"], "TasksMax="+cur["TasksMax"]); err != nil {
		return fmt.Errorf("systemd didn't take the new limits: %s", strings.TrimSpace(out))
	}
	// read them back: something with more say (an old drop-in) would leave the running slice as it was
	got := UnitProps(slice, "MemoryMax", "TasksMax", "DropInPaths")
	if want := memBytes(cur["MemoryMax"]); want > 0 && got["MemoryMax"] != strconv.FormatInt(want, 10) {
		return fmt.Errorf("the slice file says %s, but the running slice still has MemoryMax=%s; drop-ins: %s", cur["MemoryMax"], got["MemoryMax"], cmp.Or(got["DropInPaths"], "none"))
	}
	if got["TasksMax"] != "" && got["TasksMax"] != cur["TasksMax"] {
		return fmt.Errorf("the slice file says %s tasks, but the running slice still has TasksMax=%s; drop-ins: %s", cur["TasksMax"], got["TasksMax"], cmp.Or(got["DropInPaths"], "none"))
	}
	h.say("%s: memory %s, cpu %s, tasks %s", app, cur["MemoryMax"], cur["CPUQuota"], cur["TasksMax"])
	return nil
}

// memBytes is 512M or 2G in bytes, as systemd reports MemoryMax; 0 if it isn't one.
func memBytes(s string) int64 {
	if !memRE.MatchString(s) {
		return 0
	}
	n, _ := strconv.ParseInt(s[:len(s)-1], 10, 64)
	return n << map[byte]uint{'K': 10, 'M': 20, 'G': 30}[s[len(s)-1]]
}

// Create makes the user, folders, limits, deploy key and grant, and returns what to paste into GitHub.
func (h *Host) Create(o CreateOpts) (string, error) {
	if o.Memory == "" {
		o.Memory = h.S.MemoryMax
	}
	if o.CPU == "" {
		o.CPU = h.S.CPUQuota
	}
	if o.Tasks == "" {
		o.Tasks = h.S.TasksMax
	}
	o.Memory, o.CPU = normMemory(o.Memory), normCPU(o.CPU)
	if o.Repo == "" {
		o.Repo = "OWNER/REPO"
	}
	switch {
	case !names.App(o.Name):
		return "", fmt.Errorf("name: a lowercase letter, then 1-23 of a-z 0-9 -")
	case !memRE.MatchString(normMemory(o.Memory)) || !cpuRE.MatchString(normCPU(o.CPU)) || !numRE.MatchString(o.Tasks):
		return "", fmt.Errorf("memory like 256M, cpu like 50%%, tasks a number")
	case !repoRE.MatchString(o.Repo):
		return "", fmt.Errorf("repo must look like owner/name")
	}
	if _, err := LookupApp(o.Name); err == nil {
		return "", fmt.Errorf("nook-%s already exists", o.Name)
	}
	unlock, err := Lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := checkNameFree(o.Name); err != nil {
		return "", err
	}

	home := filepath.Join(config.AppsDir, o.Name)
	if out, err := Run("useradd", "--system", "--home-dir", home, "--create-home", "--shell", "/bin/bash", "--user-group", "nook-"+o.Name); err != nil {
		return "", fmt.Errorf("useradd: %s", out)
	}
	u, err := LookupApp(o.Name)
	if err != nil {
		return "", err
	}
	for _, d := range []string{"sites", "builds", "data"} {
		os.Mkdir(filepath.Join(home, d), 0o700)
	}
	// the user owns its home; nothing else (Caddy included) needs to read it
	for _, p := range []string{home, filepath.Join(home, "sites"), filepath.Join(home, "builds"), filepath.Join(home, "data")} {
		os.Chown(p, u.UID, u.GID)
		os.Chmod(p, 0o700)
	}

	config.WriteAtomic(filepath.Join(config.UnitsDir, "nook-"+o.Name+".slice"), []byte(sliceText(o.Name, o.Memory, o.CPU, o.Tasks)), 0o644)
	systemctl("daemon-reload")

	gl, _ := grants.Load(config.GrantsFile)
	g := grants.Grant{App: o.Name, Kind: "sub", Name: h.S.BaseDomain}
	if !gl.Has(g) {
		config.WriteAtomic(config.GrantsFile, []byte((append(gl, g)).Text()), 0o600)
	}

	tok, err := newToken()
	if err != nil {
		return "", err
	}
	if _, err := addTokenLocked(o.Name, "created with the app", h.By, tok); err != nil {
		return "", err
	}
	if o.Repo != "OWNER/REPO" {
		setAppRepo(o.Name, o.Repo)
	}
	return Instructions(o.Name, tok, ""), nil
}

// CreateToken creates the app like Create, and returns its first deploy token rather than the instructions.
func (h *Host) CreateToken(o CreateOpts) (string, error) {
	out, err := h.Create(o)
	if err != nil {
		return "", err
	}
	for _, f := range strings.Fields(out) {
		if token.IsAPI(f) {
			return f, nil
		}
	}
	return "", fmt.Errorf("created %s, but couldn't find its token: make one on its Deploy page", o.Name)
}

// DeployBase is the deploy API's base URL: the dashboard's address, or the IP fallback (self-signed).
func DeployBase(s config.Settings) string {
	d := config.LoadDashboard()
	if d.Host != "" {
		return "https://" + d.Host + "/api/v1/sites/"
	}
	return "https://" + s.SSHHost + ":" + d.IPPort + "/api/v1/sites/"
}

// Delete removes everything an app has. confirm must equal the name.
func (h *Host) Delete(app, confirm string) error {
	if confirm != app {
		return fmt.Errorf("type the app name to confirm")
	}
	if _, err := LookupApp(app); err != nil {
		// No user: either it's already gone, or a create or delete stopped part way. Clean up what's left
		// of it rather than refusing.
		if !names.App(app) || !appLeftovers(app) {
			return fmt.Errorf("there's no app named %s: it may already be deleted", app)
		}
		h.say("%s has no user, so it was only partly created or deleted: removing what's left", app)
	}
	unlock, err := Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := notInAnyMove(app); err != nil {
		return err
	}
	if err := providesToAMove(app); err != nil {
		return err
	}
	return h.deleteLocked(app)
}

// deleteApp is Delete for a copy that a move leaves behind.
func (h *Host) deleteApp(app string) error {
	unlock, err := Lock()
	if err != nil {
		return err
	}
	defer unlock()
	return h.deleteLocked(app)
}

func (h *Host) deleteLocked(app string) error {
	stopWatching(app)
	defer watchAgain(app) // a new app with this name is watched
	h.noticeCaddyRestart()
	for _, s := range RunningSites(app) {
		h.stopUnit(app, s)
	}
	for _, job := range CronJobs(app) {
		h.stopCron(app, job)
	}
	os.Remove(filepath.Join(config.UnitsDir, "nook-"+app+".slice"))
	systemctl("daemon-reload")
	Run("pkill", "-KILL", "-u", "nook-"+app)
	gl, _ := grants.Load(config.GrantsFile)
	var keep grants.List
	for _, g := range gl {
		if g.App != app {
			keep = append(keep, g)
		}
	}
	config.WriteAtomic(config.GrantsFile, []byte(keep.Text()), 0o600)
	tokensDropApp(app)
	if err := appTokensDropApp(app); err != nil {
		h.say("warning: %s's app tokens weren't removed: %v", app, err)
	}
	h.dropAppBindings(app)
	storeForget(app)
	freed, _ := caddyfile.Hosts(appConfig(app))
	publishing.Forget(app)
	for _, p := range []string{
		filepath.Join(config.CaddyAppsDir, app+".caddy"), filepath.Join(config.EnvDir, app+".env"), filepath.Join(config.EnvDir, app+".user.env"),
		filepath.Join(config.SSHKeysDir, "nook-"+app),
		loginPath(app), // a new app with this name starts open
		tokenSpecsPath(app),
		portsPath(app), askedPath(app), // nor with its public ports
	} {
		os.Remove(p)
	}
	for _, p := range []string{filepath.Join(config.WWWDir, app), filepath.Join(config.RuntimeDir, app), filepath.Join(config.LogDir, app), filepath.Join(config.EnvDir, app)} {
		os.RemoveAll(p)
	}
	if states, _ := filepath.Glob(filepath.Join(config.StateDir, app+"--*")); states != nil {
		for _, s := range states {
			os.Remove(s)
		}
	}
	h.publish(refusedOver(freed)) // whoever wanted one of its addresses gets it
	if _, err := LookupApp(app); err == nil {
		if out, err := Run("userdel", "nook-"+app); err != nil {
			h.say("userdel: %s", strings.TrimSpace(out))
		}
	}
	os.RemoveAll(filepath.Join(config.AppsDir, app)) // RemoveAll never follows symlinks
	h.say("deleted %s. Remove its NOOK_TOKEN secret from the GitHub repo too.", app)
	return nil
}

// Grant adds or removes a grant, then re-syncs the app.
func (h *Host) Grant(add bool, g grants.Grant) error {
	if err := notMoving(g.App); err != nil {
		return err
	}
	g.Name = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(g.Name)), "*.")
	if g.IsPorts() && add {
		ports, err := checkPortGrant(g.App, g.Ports)
		if err != nil {
			return err
		}
		g.Ports = ports
	}
	if g.IsPorts() && !add && g.Ports == "" {
		g.Ports = "0" // any: the grant for that place goes, whatever its ports
	}
	if err := grants.Valid(g); err != nil {
		return err
	}
	if _, err := LookupApp(g.App); err != nil {
		return err
	}
	unlock, err := Lock()
	if err != nil {
		return err
	}
	gl, _ := grants.Load(config.GrantsFile)
	if g.IsPorts() {
		if old, ok := gl.Find(g.App, g.Kind, g.Name); ok { // one grant per place: its ports are replaced
			gl = gl.Without(old)
			if !add {
				g = old
			}
		} else if !add {
			unlock()
			return fmt.Errorf("%s has no %s grant for %s", g.App, g.Kind, g.Name)
		}
	}
	if add && !gl.Has(g) {
		gl = append(gl, g)
	} else if !add {
		gl = gl.Without(g)
	}
	err = config.WriteAtomic(config.GrantsFile, []byte(gl.Text()), 0o600)
	unlock()
	if err != nil {
		return err
	}
	return h.Sync(g.App)
}

// appLeftovers reports whether anything of app is still on disk.
func appLeftovers(app string) bool {
	for _, p := range []string{
		filepath.Join(config.AppsDir, app), filepath.Join(config.WWWDir, app), filepath.Join(config.RuntimeDir, app), filepath.Join(config.CaddyAppsDir, app+".caddy"),
		filepath.Join(config.EnvDir, app+".env"), filepath.Join(config.EnvDir, app), filepath.Join(config.UnitsDir, "nook-"+app+".slice"),
	} {
		if _, err := os.Lstat(p); err == nil {
			return true
		}
	}
	return len(TokenList(app)) > 0
}
