package core

// Headroom: is this server big enough for what runs on it, and if not, what to add.
//
// The root helper takes a sample every 5 minutes (sampleNow) and appends it to /var/lib/nook/stats/
// samples.jsonl, keeping 30 days. Headroom turns those into one sentence, a status per resource, advice
// rows and the series the dashboard draws. No Prometheus: /proc, statfs and systemd's view of each app's
// slice are enough.
//
// The signals that matter on a small server, and why:
//   - memory: the kernel's pressure figure (PSI, /proc/pressure/memory), the share of time programs stalled
//     waiting for memory. It shows a server that's short on RAM before anything is killed. Plus available
//     memory and swap in use.
//   - CPU: CPU pressure, the share of time runnable work waited for a core.
//   - disk: free space where apps and nook's state live, and days until full at the last week's rate.
//   - each app: memory against its own limit, and kills by that limit (memory.events oom_kill), which mean
//     the app's limit is too low, not the server.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/update"
)

const (
	sampleEvery = 5 * time.Minute
	keepSamples = 30 * 24 * time.Hour

	adviceLooksBack = 7 * 24 * time.Hour
)

func statsDir() string    { return filepath.Join(config.LibDir, "stats") }
func samplesPath() string { return filepath.Join(statsDir(), "samples.jsonl") }

type DiskSample struct {
	Path   string `json:"path"`
	Total  uint64 `json:"total"`
	Free   uint64 `json:"free"` // available to unprivileged users
	Inodes uint64 `json:"inodes"`
	IFree  uint64 `json:"ifree"`
}

type AppSample struct {
	Mem    uint64 `json:"mem"`
	MemMax uint64 `json:"memMax,omitempty"` // 0: no limit
	CPUNs  uint64 `json:"cpuNs"`
	OOM    uint64 `json:"oom"`            // kills by its own memory limit, a running count
	High   uint64 `json:"high,omitempty"` // times it went over its soft line (MemoryHigh), a running count
	// microseconds its CPU limit held it back (cpu.stat throttled_usec), a running count: work held back by an
	// app's own limit counts in the server's CPU waiting too, so this says whose waiting it was
	Throttled uint64 `json:"throttledUs,omitempty"`
	Disk      uint64 `json:"disk,omitempty"` // bytes on disk, measured hourly (appdisk.go); 0 until the first
}

type Sample struct {
	T         int64                `json:"t"`
	MemTotal  uint64               `json:"memTotal"`
	MemAvail  uint64               `json:"memAvail"`
	SwapTotal uint64               `json:"swapTotal"`
	SwapFree  uint64               `json:"swapFree"`
	PSIMem    float64              `json:"psiMem"` // % of the last minute some task stalled on memory
	PSICPU    float64              `json:"psiCpu"`
	PSIIO     float64              `json:"psiIo"`
	Load1     float64              `json:"load1"`
	CPUTicks  uint64               `json:"cpuTicks,omitempty"` // all cores' time since boot (/proc/stat), a running count
	CPUIdle   uint64               `json:"cpuIdle,omitempty"`  // the idle part of it (idle and iowait)
	CPUs      int                  `json:"cpus"`
	Disks     []DiskSample         `json:"disks"`
	Apps      map[string]AppSample `json:"apps"`
}

// ---- taking samples ----

func readMeminfo() map[string]uint64 {
	m := map[string]uint64{}
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		fs := strings.Fields(v)
		if len(fs) > 0 {
			n, _ := strconv.ParseUint(fs[0], 10, 64)
			m[k] = n * 1024 // kB
		}
	}
	return m
}

// psi reads "some avg60" from /proc/pressure/KIND: 0 where the kernel doesn't report it.
func psi(kind string) float64 {
	b, err := os.ReadFile("/proc/pressure/" + kind)
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(l, "some ") {
			continue
		}
		for _, f := range strings.Fields(l) {
			if v, ok := strings.CutPrefix(f, "avg60="); ok {
				n, _ := strconv.ParseFloat(v, 64)
				return n
			}
		}
	}
	return 0
}

func diskSample(path string) (DiskSample, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return DiskSample{}, false
	}
	bs := uint64(st.Bsize)
	return DiskSample{Path: path, Total: st.Blocks * bs, Free: st.Bavail * bs, Inodes: st.Files, IFree: st.Ffree}, true
}

// diskPaths are the filesystems nook's data lives on, one entry per filesystem.
func diskPaths() []string {
	seen := map[uint64]bool{}
	var out []string
	for _, p := range []string{config.AppsDir, filepath.Dir(config.WWWDir), "/"} {
		var st syscall.Stat_t
		if syscall.Stat(p, &st) != nil || seen[st.Dev] {
			continue
		}
		seen[st.Dev] = true
		out = append(out, p)
	}
	return out
}

func appSample(app string) AppSample {
	p := UnitProps("nook-"+app+".slice", "MemoryCurrent", "MemoryMax", "CPUUsageNSec", "ControlGroup")
	num := func(k string) uint64 { n, _ := strconv.ParseUint(p[k], 10, 64); return n } // "[not set]", "infinity" -> 0
	a := AppSample{Mem: num("MemoryCurrent"), MemMax: num("MemoryMax"), CPUNs: num("CPUUsageNSec")}
	if d, ok := lastAppDisk(app); ok {
		a.Disk = d.Total
	}
	if cg := p["ControlGroup"]; cg != "" {
		if b, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", cg, "cpu.stat")); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				if v, ok := strings.CutPrefix(l, "throttled_usec "); ok {
					a.Throttled, _ = strconv.ParseUint(strings.TrimSpace(v), 10, 64)
				}
			}
		}
		if b, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", cg, "memory.events")); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				if v, ok := strings.CutPrefix(l, "oom_kill "); ok {
					a.OOM, _ = strconv.ParseUint(strings.TrimSpace(v), 10, 64)
				}
				if v, ok := strings.CutPrefix(l, "high "); ok {
					a.High, _ = strconv.ParseUint(strings.TrimSpace(v), 10, 64)
				}
			}
		}
	}
	return a
}

func sampleNow() Sample {
	mi := readMeminfo()
	s := Sample{T: time.Now().Unix(), MemTotal: mi["MemTotal"], MemAvail: mi["MemAvailable"], SwapTotal: mi["SwapTotal"], SwapFree: mi["SwapFree"],
		PSIMem: psi("memory"), PSICPU: psi("cpu"), PSIIO: psi("io"), CPUs: numCPU(), Apps: map[string]AppSample{}}
	s.CPUTicks, s.CPUIdle = readCPUTicks()
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			s.Load1, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	for _, p := range diskPaths() {
		if d, ok := diskSample(p); ok {
			s.Disks = append(s.Disks, d)
		}
	}
	for _, a := range Apps() {
		s.Apps[a] = appSample(a)
	}
	return s
}

func numCPU() int { return runtime.NumCPU() }

// readCPUTicks is all cores' time since boot and the idle part of it, from /proc/stat's first line.
func readCPUTicks() (total, idle uint64) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0
	}
	line, _, _ := strings.Cut(string(b), "\n")
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return 0, 0
	}
	for i, v := range f[1:] {
		n, _ := strconv.ParseUint(v, 10, 64)
		if i == 7 { // steal and after: guest time is already counted in user
			break
		}
		total += n
		if i == 3 || i == 4 { // idle, iowait
			idle += n
		}
	}
	return total, idle
}

// cpuUsed is the share of all cores busy between two samples, if both have the counts.
func cpuUsed(a, b Sample) (float64, bool) {
	if a.CPUTicks == 0 || b.CPUTicks <= a.CPUTicks || b.CPUIdle < a.CPUIdle {
		return 0, false
	}
	d := float64(b.CPUTicks - a.CPUTicks)
	return math.Max(0, 1-float64(b.CPUIdle-a.CPUIdle)/d), true
}

// heldBack is, for each app, the share of the time between two samples its own CPU limit held it back.
func heldBack(a, b Sample) map[string]float64 {
	dt := float64(b.T - a.T)
	out := map[string]float64{}
	if dt < 60 {
		return out
	}
	for app, y := range b.Apps {
		if x, ok := a.Apps[app]; ok && y.Throttled > x.Throttled && x.Throttled > 0 {
			out[app] = float64(y.Throttled-x.Throttled) / 1e6 / dt
		}
	}
	return out
}

// capped says whether some app's own CPU limit held it back at least a tenth of the time between two samples:
// the server's CPU waiting then is that app's, not a server short of cores.
func capped(a, b Sample) bool {
	for _, f := range heldBack(a, b) {
		if f >= 0.1 {
			return true
		}
	}
	return false
}

// RunSampler takes a sample now and every 5 minutes, keeps 30 days of them, and tells you when the
// headroom advice changes. Run inside the helper.
func RunSampler() {
	select { // the disk pass usually takes seconds; don't hold the first sample back for a slow one
	case <-diskReady:
	case <-time.After(2 * time.Minute):
	}
	for {
		recordSample(sampleNow())
		notifyIfChanged()
		time.Sleep(sampleEvery)
	}
}

func recordSample(s Sample) {
	os.MkdirAll(statsDir(), 0o755)
	b, _ := json.Marshal(s)
	f, err := os.OpenFile(samplesPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	f.Write(append(b, '\n'))
	f.Close()
	// once the file holds more than 31 days, rewrite it with the last 30
	if st, err := os.Stat(samplesPath()); err == nil && st.Size() > 8<<20 {
		all := readSamples(keepSamples)
		var out []byte
		for _, x := range all {
			b, _ := json.Marshal(x)
			out = append(append(out, b...), '\n')
		}
		config.WriteAtomic(samplesPath(), out, 0o644)
	}
}

// sampleTime is when a line's sample was taken, without decoding the rest: "t" comes first (recordSample).
func sampleTime(line []byte) (int64, bool) {
	rest, ok := bytes.CutPrefix(line, []byte(`{"t":`))
	digits, _, more := bytes.Cut(rest, []byte(","))
	if !ok || !more {
		return 0, false
	}
	t, err := strconv.ParseInt(string(digits), 10, 64)
	return t, err == nil
}

func readSamples(since time.Duration) []Sample {
	f, err := os.Open(samplesPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	cut := time.Now().Add(-since).Unix()
	var out []Sample
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if t, ok := sampleTime(sc.Bytes()); ok && t < cut {
			continue
		}
		var s Sample
		if json.Unmarshal(sc.Bytes(), &s) == nil && s.T >= cut {
			out = append(out, s)
		}
	}
	return out
}

// ---- reading them ----

type ResourceStatus struct {
	Name   string  `json:"name"`   // Memory, CPU, Disk
	Status string  `json:"status"` // ok, watch, tight
	Used   float64 `json:"used"`   // 0-1, now
	Figure string  `json:"figure"` // "2.1 of 4 GB", "12% used", "31 of 80 GB"
	Detail string  `json:"detail"`
}

type Advice struct {
	Level  string `json:"level"` // watch, tight
	Title  string `json:"title"` // "Add RAM"
	Detail string `json:"detail"`
	App    string `json:"app,omitempty"`
}

type Point struct {
	T int64   `json:"t"`
	V float64 `json:"v"`
}

type Series struct {
	Name   string  `json:"name"`
	Unit   string  `json:"unit"` // "%"
	Points []Point `json:"points"`
	Max    float64 `json:"max"` // the axis' top: 100 for a share
}

type HeadroomView struct {
	Status    string           `json:"status"`  // ok, watch, tight, or "learning" with too few samples
	Summary   string           `json:"summary"` // one sentence
	Resources []ResourceStatus `json:"resources"`
	Advice    []Advice         `json:"advice"`
	Series    []Series         `json:"series"`
	Apps      []AppTrend       `json:"apps"`            // each app's memory and where it's heading, soonest trouble first
	Since     int64            `json:"since,omitempty"` // the oldest sample shown
	Samples   int              `json:"samples"`
}

func gb(n uint64) string {
	g := float64(n) / (1 << 30)
	if g < 10 {
		return strconv.FormatFloat(math.Round(g*10)/10, 'f', -1, 64)
	}
	return strconv.FormatFloat(math.Round(g), 'f', -1, 64)
}

func mib(n uint64) string { return strconv.FormatUint(n>>20, 10) + " MB" }

var rank = map[string]int{"ok": 0, "watch": 1, "tight": 2}

func worse(a, b string) string {
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// Headroom analyses the last day (for the status and advice) and draws the given range.
func Headroom(rng string) HeadroomView {
	span := map[string]time.Duration{"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}[rng]
	if span == 0 {
		span = 24 * time.Hour
	}
	all := readSamples(keepSamples)
	v := analyse(all, time.Now())
	v.Series, v.Since = series(all, span, time.Now())
	v.Apps = appTrends(withLive(all), time.Now(), span)
	for i := range v.Apps {
		v.Apps[i].CPULimit = quotaPct(UnitProps("nook-"+v.Apps[i].App+".slice", "CPUQuotaPerSecUSec")["CPUQuotaPerSecUSec"])
	}
	return v
}

// HeadroomStatus is Headroom without its charts and app figures: what the home page shows. The advice looks back a
// week at most, so older samples aren't read.
func HeadroomStatus() HeadroomView {
	v := analyse(readSamples(adviceLooksBack), time.Now())
	v.Apps = []AppTrend{}
	return v
}

// withLive adds a reading taken now to the samples, so the app figures (a limit just changed, memory now) don't
// wait up to 5 minutes for the sampler. Only the app figures are read; the rest is copied from the last sample.
func withLive(all []Sample) []Sample {
	if len(all) == 0 || time.Now().Unix()-all[len(all)-1].T < 30 {
		return all
	}
	live := all[len(all)-1]
	live.T, live.Apps = time.Now().Unix(), map[string]AppSample{}
	for _, a := range Apps() {
		live.Apps[a] = appSample(a)
	}
	return append(all[:len(all):len(all)], live)
}

func analyse(all []Sample, now time.Time) HeadroomView {
	v := HeadroomView{Status: "ok", Resources: []ResourceStatus{}, Advice: []Advice{}, Series: []Series{}, Samples: len(all)}
	if len(all) == 0 {
		v.Status, v.Summary = "learning", "Measuring this server. The first figures appear within 5 minutes."
		return v
	}
	day := since(all, now, 24*time.Hour)
	last := all[len(all)-1]

	// memory
	mem := ResourceStatus{Name: "Memory", Status: "ok"}
	if last.MemTotal > 0 {
		used := last.MemTotal - last.MemAvail
		mem.Used = float64(used) / float64(last.MemTotal)
		mem.Figure = gb(used) + " of " + gb(last.MemTotal) + " GB"
		maxPSI, minAvail := 0.0, 1.0
		for _, s := range day {
			maxPSI = math.Max(maxPSI, s.PSIMem)
			if s.MemTotal > 0 {
				minAvail = math.Min(minAvail, float64(s.MemAvail)/float64(s.MemTotal))
			}
		}
		swapUsed := 0.0
		if last.SwapTotal > 0 {
			swapUsed = float64(last.SwapTotal-last.SwapFree) / float64(last.SwapTotal)
		}
		switch {
		case maxPSI >= 10 || minAvail < 0.05 || swapUsed > 0.5:
			mem.Status = "tight"
		case maxPSI >= 2 || minAvail < 0.15:
			mem.Status = "watch"
		}
		mem.Detail = fmt.Sprintf("Programs waited for memory up to %.0f%% of a minute today; at its fullest, %.0f%% was free.", maxPSI, minAvail*100)
		if maxPSI < 0.5 {
			mem.Detail = fmt.Sprintf("Nothing waited for memory today; at its fullest, %.0f%% was free.", minAvail*100)
		}
		if swapUsed > 0.05 {
			mem.Detail += fmt.Sprintf(" %.0f%% of swap is in use.", swapUsed*100)
		}
		switch mem.Status {
		case "tight":
			v.Advice = append(v.Advice, Advice{Level: "tight", Title: "Add RAM", Detail: mem.Detail + " Apps slow down or get killed like this; more memory is the fix, or move an app to another server."})
		case "watch":
			v.Advice = append(v.Advice, Advice{Level: "watch", Title: "Memory is getting full", Detail: mem.Detail + " Fine for now; if it keeps climbing, add RAM."})
		}
	}
	v.Resources = append(v.Resources, mem)

	// CPU: the bar is how busy the cores are; the status is how often work waited for one. Waiting while an app
	// was held back by its own CPU limit is that app's (its advice below), not a server short of cores.
	cpu := ResourceStatus{Name: "CPU", Status: "ok", Used: last.PSICPU / 100, Figure: fmt.Sprintf("%.0f%% waiting", last.PSICPU)}
	if n := len(all); n > 1 {
		if u, ok := cpuUsed(all[n-2], last); ok {
			cpu.Used, cpu.Figure = u, fmt.Sprintf("%.0f%% used, %.0f%% waiting", u*100, last.PSICPU)
		}
	}
	busy, veryBusy, held := 0, 0, 0
	for i, s := range day {
		if i > 0 && capped(day[i-1], s) {
			if s.PSICPU >= 10 {
				held++
			}
			continue
		}
		if s.PSICPU >= 10 {
			busy++
		}
		if s.PSICPU >= 25 {
			veryBusy++
		}
	}
	if n := len(day); n > 0 {
		switch {
		case float64(veryBusy)/float64(n) > 0.25:
			cpu.Status = "tight"
		case float64(busy)/float64(n) > 0.10:
			cpu.Status = "watch"
		}
		cores := fmt.Sprintf("%d %s", last.CPUs, map[bool]string{true: "core", false: "cores"}[last.CPUs == 1])
		hours := float64(busy) * sampleEvery.Hours()
		cpu.Detail = fmt.Sprintf("Work waited for a core at least a tenth of the time for %s today, on %s.", plural(int(math.Round(hours)), "hour"), cores)
		if busy == 0 {
			cpu.Detail = fmt.Sprintf("Work rarely waited for a core today, on %s.", cores)
		}
		if held > 0 {
			cpu.Detail += " Apps held back by their own CPU limits don't count here; they're listed below."
		}
		switch cpu.Status {
		case "tight":
			v.Advice = append(v.Advice, Advice{Level: "tight", Title: "Add CPU", Detail: cpu.Detail + " Requests queue up like this; more cores would answer them sooner."})
		case "watch":
			v.Advice = append(v.Advice, Advice{Level: "watch", Title: "The CPU is often busy", Detail: cpu.Detail})
		}
	}
	v.Resources = append(v.Resources, cpu)

	// disk: the fullest filesystem nook uses
	if len(last.Disks) > 0 {
		d := last.Disks[0]
		for _, x := range last.Disks[1:] {
			if x.Total > 0 && float64(x.Free)/float64(x.Total) < float64(d.Free)/float64(d.Total) {
				d = x
			}
		}
		disk := ResourceStatus{Name: "Disk", Status: "ok"}
		if d.Total > 0 {
			used := d.Total - d.Free
			disk.Used = float64(used) / float64(d.Total)
			disk.Figure = gb(used) + " of " + gb(d.Total) + " GB"
			free := float64(d.Free) / float64(d.Total)
			days := daysUntilFull(since(all, now, 7*24*time.Hour), d.Path)
			inodeFree := 1.0
			if d.Inodes > 0 {
				inodeFree = float64(d.IFree) / float64(d.Inodes)
			}
			switch {
			case free < 0.10 || (days >= 0 && days < 14) || inodeFree < 0.05:
				disk.Status = "tight"
			case free < 0.20 || (days >= 0 && days < 60) || inodeFree < 0.15:
				disk.Status = "watch"
			}
			disk.Detail = fmt.Sprintf("%.0f%% free.", free*100)
			switch {
			case days >= 0:
				disk.Detail += " At this week's rate it's full in about " + humanDays(days) + "."
			default:
				disk.Detail += " It isn't filling up."
			}
			if inodeFree < 0.15 {
				disk.Detail += fmt.Sprintf(" Only %.0f%% of its file slots (inodes) are left: something is making very many small files.", inodeFree*100)
			}
			switch disk.Status {
			case "tight":
				v.Advice = append(v.Advice, Advice{Level: "tight", Title: "Add storage", Detail: disk.Detail + " A full disk stops deploys, logs and databases."})
			case "watch":
				v.Advice = append(v.Advice, Advice{Level: "watch", Title: "Storage is filling", Detail: disk.Detail})
			}
		}
		v.Resources = append(v.Resources, disk)
	}

	// each app: killed by its own limit, or close to it
	first, firstHigh := map[string]uint64{}, map[string]uint64{}
	for _, s := range day {
		for a, x := range s.Apps {
			if _, ok := first[a]; !ok {
				first[a], firstHigh[a] = x.OOM, x.High
			}
		}
	}
	apps := make([]string, 0, len(last.Apps))
	for a := range last.Apps {
		apps = append(apps, a)
	}
	sort.Strings(apps)
	for _, a := range apps {
		x := last.Apps[a]
		if kills := x.OOM - first[a]; x.OOM >= first[a] && kills > 0 {
			v.Advice = append(v.Advice, Advice{Level: "tight", App: a, Title: "Raise " + a + "'s memory limit",
				Detail: fmt.Sprintf("Its %s limit stopped it %s today. That's its own limit, not the server's: raise it on its Manage page (or nook-admin limits "+a+" --memory ...).", mib(x.MemMax), plural(int(kills), "time"))})
		} else if x.High > firstHigh[a] {
			v.Advice = append(v.Advice, Advice{Level: "watch", App: a, Title: a + " is being squeezed for memory",
				Detail: fmt.Sprintf("It went over its soft line (90%% of its %s limit) today, so the kernel trimmed its cache and slowed it to keep it under the limit. Raise the limit if it keeps happening.", mib(x.MemMax))})
		} else if x.MemMax > 0 && float64(x.Mem)/float64(x.MemMax) > 0.9 {
			v.Advice = append(v.Advice, Advice{Level: "watch", App: a, Title: a + " is near its memory limit",
				Detail: fmt.Sprintf("Using %s of its %s. If it grows, it'll be stopped; raise the limit before then.", mib(x.Mem), mib(x.MemMax))})
		}
	}

	// each app: held back by its own CPU limit, today or in the last hour (a runaway that just started)
	if len(day) > 1 {
		hour := since(day, now, time.Hour)
		over := func(in []Sample, a string) float64 {
			if len(in) < 2 {
				return 0
			}
			x, y := in[0].Apps[a], in[len(in)-1].Apps[a]
			dt := float64(in[len(in)-1].T - in[0].T)
			if dt < 600 || y.Throttled <= x.Throttled || x.Throttled == 0 {
				return 0
			}
			return float64(y.Throttled-x.Throttled) / 1e6 / dt
		}
		for _, a := range apps {
			today, recent := over(day, a), over(hour, a)
			if today < 0.1 && recent < 0.1 {
				continue
			}
			detail := fmt.Sprintf("Its CPU limit held it back %.0f%% of the time today", today*100)
			if recent >= 0.1 {
				detail += fmt.Sprintf(", and %.0f%% in the last hour", recent*100)
			}
			v.Advice = append(v.Advice, Advice{Level: "watch", App: a, Title: a + " is held back by its CPU limit",
				Detail: detail + ". That's its own limit, not the server: raise it if it should get more, or look at why it's that busy."})
		}
	}

	// each app: heading for its limit, from the trend of its memory since it last restarted
	advised := map[string]bool{}
	for _, a := range v.Advice {
		advised[a.App] = true
	}
	for _, a := range trendAdvice(appTrends(all, now, 24*time.Hour), now) {
		if !advised[a.App] {
			v.Advice = append(v.Advice, a)
		}
	}
	if a, ok := backupAdvice(GetBackupStatus(), now); ok {
		v.Advice = append(v.Advice, a)
	}

	for _, r := range v.Resources {
		v.Status = worse(v.Status, r.Status)
	}
	for _, a := range v.Advice {
		v.Status = worse(v.Status, a.Level)
	}
	v.Summary = summary(v, last)
	return v
}

func summary(v HeadroomView, last Sample) string {
	if v.Status == "ok" {
		parts := []string{}
		for _, r := range v.Resources {
			if r.Name != "CPU" && r.Figure != "" {
				parts = append(parts, strings.ToLower(r.Name)+" "+r.Figure)
			}
		}
		return "Plenty of headroom: " + strings.Join(parts, ", ") + "."
	}
	titles := []string{}
	for _, a := range v.Advice {
		if a.Level == v.Status {
			titles = append(titles, strings.ToLower(a.Title[:1])+a.Title[1:])
		}
	}
	if v.Status == "tight" {
		return "This server needs attention: " + strings.Join(titles, ", ") + "."
	}
	return "Fine for now. Keep an eye on it: " + strings.Join(titles, ", ") + "."
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

func humanDays(d float64) string {
	switch {
	case d < 2:
		return "a day"
	case d < 14:
		return plural(int(math.Round(d)), "day")
	case d < 60:
		return plural(int(math.Round(d/7)), "week")
	case d < 730:
		return plural(int(math.Round(d/30)), "month")
	}
	return plural(int(math.Round(d/365)), "year")
}

func since(all []Sample, now time.Time, d time.Duration) []Sample {
	cut := now.Add(-d).Unix()
	i := sort.Search(len(all), func(i int) bool { return all[i].T >= cut })
	return all[i:]
}

// daysUntilFull fits a line through the used bytes of path's filesystem and says when it reaches the
// total. -1: not growing, or under a day of history.
func daysUntilFull(week []Sample, path string) float64 {
	var xs, ys []float64
	var total float64
	for _, s := range week {
		for _, d := range s.Disks {
			if d.Path == path && d.Total > 0 {
				xs, ys = append(xs, float64(s.T)), append(ys, float64(d.Total-d.Free))
				total = float64(d.Total)
			}
		}
	}
	if len(xs) < 2 || xs[len(xs)-1]-xs[0] < 86400 {
		return -1
	}
	var mx, my float64
	for i := range xs {
		mx, my = mx+xs[i], my+ys[i]
	}
	mx, my = mx/float64(len(xs)), my/float64(len(xs))
	var num, den float64
	for i := range xs {
		num += (xs[i] - mx) * (ys[i] - my)
		den += (xs[i] - mx) * (xs[i] - mx)
	}
	if den == 0 {
		return -1
	}
	slope := num / den             // bytes per second
	if slope <= total*1e-9/86400 { // under a millionth of the disk a day: flat
		return -1
	}
	return (total - ys[len(ys)-1]) / slope / 86400
}

// series is what the dashboard draws: memory used, CPU used (all cores), CPU waiting (work that waited for a
// core, apps held back by their own limits included) and disk used, as shares, averaged into at
// most 200 points.
func series(all []Sample, span time.Duration, now time.Time) ([]Series, int64) {
	in := since(all, now, span)
	if len(in) == 0 {
		return []Series{}, 0
	}
	buckets := int(math.Min(200, float64(len(in))))
	step := span.Seconds() / float64(buckets)
	start := float64(now.Add(-span).Unix())
	type acc struct{ n, mem, cpu, cpuN, wait, disk float64 }
	acs := make([]acc, buckets)
	for j, s := range in {
		i := int((float64(s.T) - start) / step)
		if i < 0 || i >= buckets {
			continue
		}
		a := &acs[i]
		a.n++
		if s.MemTotal > 0 {
			a.mem += float64(s.MemTotal-s.MemAvail) / float64(s.MemTotal) * 100
		}
		a.wait += s.PSICPU
		if j > 0 {
			if u, ok := cpuUsed(in[j-1], s); ok {
				a.cpu += u * 100
				a.cpuN++
			}
		}
		if len(s.Disks) > 0 && s.Disks[0].Total > 0 {
			a.disk += float64(s.Disks[0].Total-s.Disks[0].Free) / float64(s.Disks[0].Total) * 100
		}
	}
	mk := func(name string, pick func(acc) float64, count func(acc) float64) Series {
		sr := Series{Name: name, Unit: "%", Max: 100, Points: []Point{}}
		for i, a := range acs {
			if n := count(a); n > 0 {
				sr.Points = append(sr.Points, Point{T: int64(start + (float64(i)+0.5)*step), V: math.Round(pick(a)/n*10) / 10})
			}
		}
		return sr
	}
	all1 := func(a acc) float64 { return a.n }
	return []Series{
		mk("Memory used", func(a acc) float64 { return a.mem }, all1),
		mk("CPU used", func(a acc) float64 { return a.cpu }, func(a acc) float64 { return a.cpuN }),
		mk("CPU waiting", func(a acc) float64 { return a.wait }, all1),
		mk("Disk used", func(a acc) float64 { return a.disk }, all1),
	}, in[0].T
}

// notifyIfChanged sends one notification when the headroom status changes, not on every sample.
func notifyIfChanged() {
	v := analyse(readSamples(keepSamples), time.Now())
	if v.Status == "learning" {
		return
	}
	file := filepath.Join(statsDir(), "last-status")
	prev, _ := os.ReadFile(file)
	if string(prev) == v.Status {
		return
	}
	os.WriteFile(file, []byte(v.Status), 0o644)
	if len(prev) == 0 && v.Status == "ok" {
		return // the first look: nothing to report
	}
	update.Notify("nook: "+map[string]string{"ok": "plenty of headroom again", "watch": "server getting full", "tight": "server needs attention"}[v.Status], v.Summary)
}
