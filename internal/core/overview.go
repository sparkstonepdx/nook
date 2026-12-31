package core

// What the dashboard's Apps page needs from systemd and from each site's nook.json, read without a process for each.

import (
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/sparkstonepdx/nook/internal/grants"
	"github.com/sparkstonepdx/nook/internal/publishing"
)

var overviewProps = []string{
	"ActiveState", "SubState", "Result", "MainPID", "NRestarts",
	"MemoryCurrent", "MemoryMax", "CPUQuotaPerSecUSec", "TasksCurrent", "TasksMax",
	"NextElapseUSecRealtime", "LastTriggerUSec",
	"InvocationID", // Caddy's: which run of it is going
}

func sliceUnit(app string) string { return "nook-" + app + ".slice" }

// overviewUnits is every unit the page shows something about.
func overviewUnits(apps []AppInfo) []string {
	var units []string
	for _, app := range apps {
		units = append(units, sliceUnit(app.Name))
		for _, site := range app.Sites {
			switch {
			case site.Kind == "cron":
				units = append(units, CronUnit(app.Name, site.Name)+".timer", CronUnit(app.Name, site.Name)+".service")
			case site.Running:
				units = append(units, UnitName(app.Name, site.Name))
			}
		}
	}
	return units
}

// addUnits fills in what systemd knows about the app and its sites.
func (app *AppInfo) addUnits(units map[string]map[string]string) {
	slice := units[sliceUnit(app.Name)]
	app.Memory, app.MemoryMax, app.CPU = mb(slice["MemoryCurrent"]), mb(slice["MemoryMax"]), slice["CPUQuotaPerSecUSec"]
	app.Tasks, app.TasksMax = slice["TasksCurrent"], slice["TasksMax"]
	for i := range app.Sites {
		site := &app.Sites[i]
		switch {
		case site.Kind == "cron":
			timer, job := units[CronUnit(app.Name, site.Name)+".timer"], units[CronUnit(app.Name, site.Name)+".service"]
			site.Next, site.Last, site.Result, site.Active = timer["NextElapseUSecRealtime"], timer["LastTriggerUSec"], job["Result"], job["ActiveState"]
		case site.Running:
			unit := units[UnitName(app.Name, site.Name)]
			site.Active, site.Sub, site.PID, site.Memory, site.Restarts = unit["ActiveState"], unit["SubState"], unit["MainPID"], unit["MemoryCurrent"], unit["NRestarts"]
		}
	}
}

// addPublished fills in which sites Caddy serves in this run of it, and why the others aren't live.
func (h *Host) addPublished(app *AppInfo, caddyRun, dashboardHost string, granted grants.List) {
	serving := servedHosts(app.Name, caddyRun)
	var others map[string]string
	for i := range app.Sites {
		site := &app.Sites[i]
		site.Live = site.Host != "" && slices.Contains(serving, site.Host)
		if site.Host == "" || site.Live {
			continue
		}
		if others == nil {
			others = otherCaddyFiles(app.Name)
		}
		site.Refused = h.refuse(app.Name, site.Host, dashboardHost, granted, others)
		if site.published.State.Answer() == publishing.AnswerFailed {
			site.Failed = site.published.Reason()
		}
	}
}

// fileVersion tells one version of a file from the next: a write or a swap changes the change time, which an app
// can't set.
type fileVersion struct {
	device, inode  uint64
	size           int64
	modified       syscall.Timespec
	statusModified syscall.Timespec
}

func versionOf(file *syscall.Stat_t) fileVersion {
	return fileVersion{uint64(file.Dev), file.Ino, file.Size, file.Mtim, file.Ctim}
}

// settledAfter: a file changed more recently than this could change again under the same timestamp (the kernel's
// clock for files moves in ticks of a few milliseconds), so its answer isn't kept.
const settledAfter = time.Second

func settled(file *syscall.Stat_t, now time.Time) bool {
	return now.Sub(time.Unix(file.Ctim.Unix())) > settledAfter
}

type loginAnswer struct {
	version fileVersion
	asks    bool
}

type loginAnswers struct {
	mu     sync.Mutex
	answer map[string]loginAnswer // by app/site
}

var manifestLogins = loginAnswers{answer: map[string]loginAnswer{}}

// manifestAsksLogin is whether the site's nook.json has "auth": "nook-login". Reading it takes a process running as
// the app's user, so the answer is kept until the file changes.
func manifestAsksLogin(u *AppUser, sites *dirFD, site string) bool {
	read := func() bool {
		m, err := u.readManifest(site)
		return err == nil && m.Auth == "nook-login"
	}
	started := time.Now()
	file, err := sites.lstatIn(site, "nook.json")
	if err == syscall.ENOENT {
		return false
	}
	if err != nil || !isFile(file) { // a link can lead to a file that changes without the link changing
		return read()
	}
	return manifestLogins.get(u.Name+"/"+site, versionOf(file), settled(file, started), read)
}

func (l *loginAnswers) get(key string, version fileVersion, keep bool, read func() bool) bool {
	l.mu.Lock()
	kept, ok := l.answer[key]
	l.mu.Unlock()
	if ok && kept.version == version {
		return kept.asks
	}
	asks := read()
	if keep {
		l.mu.Lock()
		l.answer[key] = loginAnswer{version, asks}
		l.mu.Unlock()
	}
	return asks
}
