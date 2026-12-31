package core

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

const gib = 1 << 30

// day makes 288 samples over the last 24 h with f filling in each one.
func day(now time.Time, f func(i int, s *Sample)) []Sample {
	var out []Sample
	for i := 0; i < 288; i++ {
		s := Sample{T: now.Add(-24*time.Hour + time.Duration(i)*5*time.Minute).Unix(), MemTotal: 4 * gib, MemAvail: 2 * gib, CPUs: 2,
			Disks: []DiskSample{{Path: "/", Total: 80 * gib, Free: 50 * gib, Inodes: 1000, IFree: 900}}, Apps: map[string]AppSample{}}
		f(i, &s)
		out = append(out, s)
	}
	return out
}

func TestHeadroomPlenty(t *testing.T) {
	now := time.Now()
	v := analyse(day(now, func(int, *Sample) {}), now)
	if v.Status != "ok" || len(v.Advice) != 0 || !strings.HasPrefix(v.Summary, "Plenty of headroom: memory 2 of 4 GB, disk 30 of 80 GB") {
		t.Fatalf("%s %q %+v", v.Status, v.Summary, v.Advice)
	}
}

func TestHeadroomMemoryTight(t *testing.T) {
	now := time.Now()
	v := analyse(day(now, func(i int, s *Sample) {
		if i > 200 {
			s.PSIMem, s.MemAvail = 18, gib/10
		}
	}), now)
	if v.Status != "tight" || v.Advice[0].Title != "Add RAM" || !strings.Contains(v.Summary, "add RAM") {
		t.Fatalf("%s %q %+v", v.Status, v.Summary, v.Advice)
	}
}

func TestHeadroomCPU(t *testing.T) {
	now := time.Now()
	v := analyse(day(now, func(i int, s *Sample) { s.PSICPU = 40 }), now)
	if v.Status != "tight" || v.Advice[0].Title != "Add CPU" {
		t.Fatalf("%s %+v", v.Status, v.Advice)
	}
	v = analyse(day(now, func(i int, s *Sample) {
		if i%5 == 0 {
			s.PSICPU = 12
		}
	}), now)
	if v.Status != "watch" {
		t.Fatalf("busy a fifth of the time: %s", v.Status)
	}
}

// An app pinned at its own 50% CPU limit on a 2-core server: the server's CPU waiting reads high, but the
// cores are a quarter used. That's the app's limit (its own advice), not "Add CPU".
func TestHeadroomCPUHeldByLimit(t *testing.T) {
	now := time.Now()
	v := analyse(day(now, func(i int, s *Sample) {
		s.PSICPU = 89
		s.CPUTicks, s.CPUIdle = uint64(1000+i*60000), uint64(1000+i*45000) // 25% of all cores busy
		s.Apps["relay"] = AppSample{Throttled: uint64(1 + i*150_000_000)}  // held back half of each 5 minutes
		s.Apps["blog"] = AppSample{}
	}), now)
	cpu := v.Resources[1]
	if cpu.Status != "ok" || cpu.Figure != "25% used, 89% waiting" || !strings.Contains(cpu.Detail, "held back by their own CPU limits") {
		t.Fatalf("%+v", cpu)
	}
	if len(v.Advice) != 1 || v.Advice[0].App != "relay" || v.Advice[0].Title != "relay is held back by its CPU limit" ||
		!strings.Contains(v.Advice[0].Detail, "50% of the time today, and 50% in the last hour") {
		t.Fatalf("%+v", v.Advice)
	}
	// one that started running away half an hour ago is named already
	v = analyse(day(now, func(i int, s *Sample) {
		s.Apps["relay"] = AppSample{Throttled: uint64(1 + max(0, i-281)*270_000_000)}
	}), now)
	if len(v.Advice) != 1 || !strings.Contains(v.Advice[0].Detail, "in the last hour") {
		t.Fatalf("recent: %+v", v.Advice)
	}
	sr, _ := series(day(now, func(i int, s *Sample) { s.CPUTicks, s.CPUIdle = uint64(1000+i*60000), uint64(1000+i*45000) }), 24*time.Hour, now)
	if sr[1].Name != "CPU used" || len(sr[1].Points) == 0 || sr[1].Points[len(sr[1].Points)-1].V != 25 {
		t.Fatalf("%+v", sr[1])
	}
}

func TestHeadroomDiskFilling(t *testing.T) {
	now := time.Now()
	// 7 days, losing 2 GB a day from 20 GB free: full in about 10 days
	var all []Sample
	for i := 0; i < 7*288; i++ {
		ts := now.Add(-7*24*time.Hour + time.Duration(i)*5*time.Minute)
		free := uint64(34*gib) - uint64(float64(2*gib)*float64(i)/288)
		all = append(all, Sample{T: ts.Unix(), MemTotal: 4 * gib, MemAvail: 3 * gib, Disks: []DiskSample{{Path: "/", Total: 80 * gib, Free: free, Inodes: 10, IFree: 9}}})
	}
	v := analyse(all, now)
	d := v.Resources[2]
	if d.Status != "tight" || !strings.Contains(d.Detail, "full in about 10 days") || v.Advice[0].Title != "Add storage" {
		t.Fatalf("%+v %+v", d, v.Advice)
	}
}

func TestHeadroomAppLimit(t *testing.T) {
	now := time.Now()
	v := analyse(day(now, func(i int, s *Sample) {
		oom := uint64(0)
		if i > 100 {
			oom = 3
		}
		s.Apps["kinlog"] = AppSample{Mem: 250 << 20, MemMax: 256 << 20, OOM: oom}
		s.Apps["blog"] = AppSample{Mem: 240 << 20, MemMax: 256 << 20}
	}), now)
	if len(v.Advice) != 2 || v.Advice[0].Title != "blog is near its memory limit" || v.Advice[1].Title != "Raise kinlog's memory limit" || !strings.Contains(v.Advice[1].Detail, "3 times") {
		t.Fatalf("%+v", v.Advice)
	}
	if v.Status != "tight" {
		t.Fatalf("status %s", v.Status)
	}
}

func TestHeadroomSeries(t *testing.T) {
	now := time.Now()
	sr, since := series(day(now, func(i int, s *Sample) { s.PSICPU = float64(i % 10) }), 24*time.Hour, now)
	if len(sr) != 4 || len(sr[0].Points) == 0 || len(sr[0].Points) > 200 || since == 0 || sr[0].Points[0].V != 50 {
		t.Fatalf("%d %d %v", len(sr), len(sr[0].Points), sr[0].Points[:1])
	}
}

func TestPreviewHosts(t *testing.T) {
	for h, want := range map[string]bool{"blog-pr-12.example.com": true, "pr-12.blog.example.com": true, "pr-3.client.com": true, "blog.example.com": false, "april.example.com": false, "pr.example.com": false} {
		if previewRE.MatchString(h) != want {
			t.Errorf("%s: want preview %v", h, want)
		}
	}
}

func TestHeadroomSqueezed(t *testing.T) {
	now := time.Now()
	v := analyse(day(now, func(i int, s *Sample) {
		high := uint64(5)
		if i > 200 {
			high = 40
		}
		s.Apps["subduction"] = AppSample{Mem: 600 << 20, MemMax: 700 << 20, High: high}
		s.Apps["calm"] = AppSample{Mem: 100 << 20, MemMax: 700 << 20, High: 5} // went over before today: old news
	}), now)
	if len(v.Advice) != 1 || v.Advice[0].Title != "subduction is being squeezed for memory" || v.Advice[0].Level != "watch" {
		t.Fatalf("%+v", v.Advice)
	}
}

func TestMemoryHigh(t *testing.T) {
	for in, want := range map[string]string{"700M": "645120K", "2G": "1887436K", "512M": "471859K", "100K": "90K", "infinity": "", "": ""} {
		if got := memoryHigh(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
	if s := sliceText("blog", "512M", "50%", "256"); !strings.Contains(s, "MemoryMax=512M\nMemoryHigh=471859K\nCPUQuota=50%") {
		t.Fatal(s)
	}
	if s := sliceText("blog", "infinity", "50%", "256"); strings.Contains(s, "MemoryHigh") {
		t.Fatal(s)
	}
}

// HeadroomStatus reads a week of samples, not all of them: what it says has to be the same.
func TestHeadroomLooksBackAWeek(t *testing.T) {
	now := time.Now()
	var all []Sample
	for at := now.Add(-20 * 24 * time.Hour); at.Before(now); at = at.Add(time.Hour) {
		age := uint64(now.Sub(at).Hours())
		all = append(all, Sample{T: at.Unix(), MemTotal: 4 << 30, MemAvail: 1 << 30, CPUs: 2,
			Disks: []DiskSample{{Path: "/", Total: 80 << 30, Free: 20<<30 + age<<26}},
			Apps:  map[string]AppSample{"fern": {Mem: 240<<20 - age<<18, MemMax: 256 << 20, OOM: 1}}})
	}
	want, got := analyse(all, now), analyse(since(all, now, adviceLooksBack), now)
	want.Samples, got.Samples = 0, 0
	if len(want.Advice) == 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("a week: %+v\nall: %+v", got, want)
	}
}
