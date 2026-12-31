package core

import (
	"errors"
	"testing"
	"time"
)

const longerThanAnyTest = time.Minute

func healthList() []AppInfo {
	site := func(name string) SiteInfo {
		return SiteInfo{Name: name, Kind: "web", Active: "active", Health: "/healthz"}
	}
	return []AppInfo{{Name: "shop", Sites: []SiteInfo{site("quick"), site("slow"), {Name: "plain", Kind: "static"}}}}
}

func TestHealthListDoesNotWaitForASlowSite(t *testing.T) {
	answer, asked := make(chan error), make(chan struct{}, 10)
	checks := healthChecks{ask: func(q healthQuestion) error {
		if q.site == "slow" {
			asked <- struct{}{}
			return <-answer
		}
		return nil
	}}
	read := func(quick time.Duration) (quickSite, slowSite, plain SiteInfo) {
		apps := healthList()
		checks.fill(apps, quick)
		return apps[0].Sites[0], apps[0].Sites[1], apps[0].Sites[2]
	}
	finish := func(err error) { // answers the check that's going on, and waits until it's recorded
		var slow *healthCheck
		for question, check := range checks.checks {
			if question.site == "slow" {
				slow = check
			}
		}
		answer <- err
		<-slow.done
	}

	_, slow, plain := read(time.Millisecond)
	if !slow.Checking || slow.Healthy != nil {
		t.Fatalf("not answered yet: %+v", slow)
	}
	if plain.Checking || plain.Healthy != nil {
		t.Fatalf("a site with no health path: %+v", plain)
	}
	read(time.Millisecond)
	<-asked
	if len(asked) != 0 {
		t.Fatal("asked again before the first check finished")
	}

	finish(errors.New("no answer"))
	_, slow, _ = read(time.Millisecond) // asks again; the failure is still what's known
	if slow.Checking || slow.Healthy == nil || *slow.Healthy || slow.Problem != "no answer" {
		t.Fatalf("failed, and being asked again: %+v", slow)
	}

	finish(nil)
	_, slow, _ = read(time.Millisecond) // it worked last time, but it isn't answering now: don't say it is
	if !slow.Checking || slow.Healthy != nil || slow.Problem != "" {
		t.Fatalf("worked before, not answered now: %+v", slow)
	}
	finish(nil)
}

func TestHealthListHasQuickAnswers(t *testing.T) {
	checks := healthChecks{ask: func(q healthQuestion) error {
		if q.site == "slow" {
			return errors.New("/healthz answered 500")
		}
		return nil
	}}
	apps := healthList()
	checks.fill(apps, longerThanAnyTest)
	quick, failing := apps[0].Sites[0], apps[0].Sites[1]
	if quick.Healthy == nil || !*quick.Healthy || quick.Checking {
		t.Errorf("healthy: %+v", quick)
	}
	if failing.Healthy == nil || *failing.Healthy || failing.Problem != "/healthz answered 500" {
		t.Errorf("failing: %+v", failing)
	}
	checks.fill([]AppInfo{}, longerThanAnyTest)
	if len(checks.checks) != 0 {
		t.Error("kept the checks of sites that are gone")
	}
}
