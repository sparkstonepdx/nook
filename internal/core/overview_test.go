package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

// stubSystemctl puts a systemctl on PATH that logs each call's arguments and then runs script.
func stubSystemctl(t *testing.T, script string) (calls func() []string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\necho \"$*\" >> "+log+"\n"+script), 0o755)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

func TestUnitsPropsAsksOnce(t *testing.T) {
	calls := stubSystemctl(t, `printf 'Names=nook-fern.slice\nMemoryCurrent=[not set]\n\nActiveState=active\nNames=caddy.service web.service\n'`)
	got := UnitsProps([]string{"nook-fern.slice", "caddy.service"}, "ActiveState", "MemoryCurrent")
	if got["nook-fern.slice"]["MemoryCurrent"] != "[not set]" || got["nook-fern.slice"]["ActiveState"] != "" {
		t.Fatalf("slice: %v", got["nook-fern.slice"])
	}
	if got["caddy.service"]["ActiveState"] != "active" || got["web.service"]["ActiveState"] != "active" {
		t.Fatalf("a unit under each of its names: %v", got)
	}
	if want := []string{"show -p Names,ActiveState,MemoryCurrent nook-fern.slice caddy.service"}; !reflect.DeepEqual(calls(), want) {
		t.Fatalf("calls: %q", calls())
	}
}

func TestUnitsPropsAfterAUnitItCantRead(t *testing.T) {
	calls := stubSystemctl(t, `case "$*" in
*oak*fern*) printf 'Names=nook-oak.slice\nActiveState=active\n'; exit 1;;
*fern*) printf 'ActiveState=inactive\n';;
esac`)
	got := UnitsProps([]string{"nook-oak.slice", "nook-fern.slice"}, "ActiveState")
	if got["nook-oak.slice"]["ActiveState"] != "active" || got["nook-fern.slice"]["ActiveState"] != "inactive" {
		t.Fatalf("%v", got)
	}
	if len(calls()) != 2 {
		t.Fatalf("calls: %q", calls())
	}
}

func TestOverviewUnitsReachTheirSites(t *testing.T) {
	apps := []AppInfo{{Name: "fern", Sites: []SiteInfo{
		{Name: "www", Kind: "web", Running: true}, {Name: "nightly", Kind: "cron"}, {Name: "docs", Kind: "static"},
	}}}
	want := []string{"nook-fern.slice", "nook-sync@fern.path", "nook-site-fern--www.service", "nook-cron-fern--nightly.timer", "nook-cron-fern--nightly.service"}
	if got := overviewUnits(apps); !reflect.DeepEqual(got, want) {
		t.Fatalf("units: %q", got)
	}
	apps[0].addUnits(map[string]map[string]string{
		"nook-fern.slice":                 {"MemoryCurrent": "52428800", "MemoryMax": "268435456", "CPUQuotaPerSecUSec": "500ms", "TasksCurrent": "7", "TasksMax": "256"},
		"nook-site-fern--www.service":     {"ActiveState": "failed", "SubState": "failed", "MainPID": "0", "NRestarts": "3"},
		"nook-cron-fern--nightly.timer":   {"ActiveState": "active", "NextElapseUSecRealtime": "tomorrow", "LastTriggerUSec": "today"},
		"nook-cron-fern--nightly.service": {"ActiveState": "inactive", "Result": "exit-code"},
	})
	app, web, cron := apps[0], apps[0].Sites[0], apps[0].Sites[1]
	if app.Memory != "50M" || app.MemoryMax != "256M" || app.CPU != "500ms" || app.Tasks != "7" || app.TasksMax != "256" || app.Watcher != "?" {
		t.Fatalf("app: %+v", app)
	}
	if web.Active != "failed" || web.Sub != "failed" || web.PID != "0" || web.Restarts != "3" {
		t.Fatalf("web: %+v", web)
	}
	if cron.Active != "inactive" || cron.Result != "exit-code" || cron.Next != "tomorrow" || cron.Last != "today" {
		t.Fatalf("cron: %+v", cron)
	}
}

func TestLoginAnswerKeptUntilTheFileChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nook.json")
	stat := func() *syscall.Stat_t {
		var st syscall.Stat_t
		if err := syscall.Lstat(path, &st); err != nil {
			t.Fatal(err)
		}
		return &st
	}
	reads := 0
	kept := loginAnswers{answer: map[string]loginAnswer{}}
	ask := func(keep bool) bool {
		return kept.get("fern/www", versionOf(stat()), keep, func() bool {
			reads++
			b, _ := os.ReadFile(path)
			return strings.Contains(string(b), "nook-login")
		})
	}
	os.WriteFile(path, []byte(`{"auth":"nook-login"}`), 0o644)
	if !ask(false) || !ask(true) || !ask(true) || reads != 2 {
		t.Fatalf("read %d times: an answer that wasn't kept should be read again, a kept one not", reads)
	}
	// a deploy swaps in another file, here with the same size and modification time
	before := stat()
	os.WriteFile(path+".new", []byte(`{"auth":"nook-token"}`), 0o644)
	os.Chtimes(path+".new", time.Time{}, time.Unix(before.Mtim.Unix()))
	os.Rename(path+".new", path)
	if ask(true) || reads != 3 {
		t.Fatalf("still the old file's answer (%d reads)", reads)
	}
}

func TestSettled(t *testing.T) {
	changed := time.Unix(1_800_000_000, 0)
	file := &syscall.Stat_t{Ctim: syscall.NsecToTimespec(changed.UnixNano())}
	if settled(file, changed.Add(settledAfter/2)) || !settled(file, changed.Add(2*settledAfter)) {
		t.Fatal("only a file that's been left alone for a moment is settled")
	}
}

func TestSampleTime(t *testing.T) {
	line, _ := json.Marshal(Sample{T: 1_800_000_000, MemTotal: 5})
	if got, ok := sampleTime(line); !ok || got != 1_800_000_000 {
		t.Fatalf("%d %v from %s", got, ok, line)
	}
	for _, other := range []string{"", `{"t":`, `{"t":12`, `{"memTotal":5,"t":12}`, `{"t":"x",`} {
		if _, ok := sampleTime([]byte(other)); ok {
			t.Errorf("a time from %q", other)
		}
	}
}
