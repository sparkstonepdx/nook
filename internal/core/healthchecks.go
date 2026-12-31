package core

// The dashboard's health checks. The app list doesn't wait for them: a site that answers straight away is in the list
// it was asked for, and one that doesn't says it's being checked, while the same check goes on for the next list.

import (
	"sync"
	"time"
)

const (
	healthCheckTimeout = 2 * time.Second
	// quickAnswer is how long the app list gives sites to answer. A slower one isn't missed, only shown a list later.
	quickAnswer = 150 * time.Millisecond
)

type healthQuestion struct {
	app, site, path string
	web             bool
}

// healthCheck is one site's: being asked while done is open, then answered with problem ("" when healthy).
type healthCheck struct {
	done    chan struct{}
	problem string
	// failedBefore is the last answer, when it was a failure: until the site answers again, that's still what's known.
	failedBefore string
}

func (c *healthCheck) answered() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

type healthChecks struct {
	ask    func(healthQuestion) error
	mu     sync.Mutex
	checks map[healthQuestion]*healthCheck
}

var siteHealth = healthChecks{ask: func(q healthQuestion) error {
	return probeHealth(q.app, q.site, q.path, q.web, healthCheckTimeout)
}}

// start asks each question that isn't being asked already, and forgets sites that are gone.
func (h *healthChecks) start(questions []healthQuestion) map[healthQuestion]*healthCheck {
	h.mu.Lock()
	defer h.mu.Unlock()
	current := map[healthQuestion]*healthCheck{}
	for _, question := range questions {
		check := h.checks[question]
		if check == nil || check.answered() {
			next := &healthCheck{done: make(chan struct{})}
			if check != nil {
				next.failedBefore = check.problem
			}
			check = next
			go func() {
				if err := h.ask(question); err != nil {
					next.problem = err.Error()
				}
				close(next.done)
			}()
		}
		current[question] = check
	}
	h.checks = current
	return current
}

// fill puts what's known about each site's health in the list, waiting at most quick for the answers.
func (h *healthChecks) fill(apps []AppInfo, quick time.Duration) {
	sites := map[healthQuestion]*SiteInfo{}
	var questions []healthQuestion
	for i := range apps {
		for j := range apps[i].Sites {
			site := &apps[i].Sites[j]
			if site.Health == "" || site.Active != "active" {
				continue
			}
			question := healthQuestion{apps[i].Name, site.Name, site.Health, site.Kind == "web"}
			sites[question] = site
			questions = append(questions, question)
		}
	}
	limit := time.NewTimer(quick)
	defer limit.Stop()
	timeIsUp := false
	for question, check := range h.start(questions) {
		if !timeIsUp {
			select {
			case <-check.done:
			case <-limit.C:
				timeIsUp = true
			}
		}
		sites[question].setHealth(check)
	}
}

func (site *SiteInfo) setHealth(check *healthCheck) {
	problem := check.failedBefore
	if check.answered() {
		problem = check.problem
	} else if problem == "" {
		site.Checking = true
		return
	}
	healthy := problem == ""
	site.Healthy, site.Problem = &healthy, problem
}
