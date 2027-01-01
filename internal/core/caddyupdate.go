package core

// Updates of the Caddy that came from caddyserver.com with a DNS plugin. apt is told to leave it alone, so the
// system check looks for a newer one itself and lists it with the server's packages: as a security fix when the
// running version has a known vulnerability that the newest doesn't.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sparkstonepdx/nook/internal/update"
)

const (
	caddyPackage       = "caddy"
	caddyModule        = "github.com/caddyserver/caddy/v2"
	largestCaddyAnswer = 20 << 20
	caddyAnswerEvery   = 500 * time.Millisecond
)

// vars for tests
var (
	caddyLatestURL     = "https://proxy.golang.org/" + caddyModule + "/@latest"
	vulnerabilitiesURL = "https://api.osv.dev/v1/query"
	caddyProbeURL      = "http://127.0.0.1/"
	caddyAnswerWait    = 20 * time.Second
	caddyCheckHTTP     = &http.Client{Timeout: 30 * time.Second}
	// any answer counts, redirects and 404s too
	caddyProbeHTTP = &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
)

// ownCaddyBuild is whether this Caddy came from caddyserver.com with a plugin, and so isn't apt's to update.
func ownCaddyBuild(info CaddyInfo) bool {
	if !info.Held {
		return false
	}
	for _, hasPlugin := range info.Modules {
		if hasPlugin {
			return true
		}
	}
	return false
}

// waitingCaddy is the update for nook's own Caddy build, nil when there's none. With an error beside an update, it
// couldn't be told whether it's a security fix.
func waitingCaddy(info CaddyInfo) (*SystemPackage, error) {
	if !ownCaddyBuild(info) {
		return nil, nil
	}
	latest, err := latestCaddy()
	if err != nil {
		return nil, fmt.Errorf("couldn't check for a newer Caddy: %v", err)
	}
	if !update.Newer(latest, info.Version) {
		return nil, nil
	}
	waiting := &SystemPackage{Name: caddyPackage, From: info.Version, To: latest, CaddyBuild: true}
	if waiting.Security, err = fixesVulnerability(info.Version, latest); err != nil {
		return waiting, fmt.Errorf("couldn't check whether the newer Caddy is a security fix: %v", err)
	}
	return waiting, nil
}

func latestCaddy() (string, error) {
	resp, err := caddyCheckHTTP.Get(caddyLatestURL)
	if err != nil {
		return "", err
	}
	var latest struct{ Version string }
	if err := readAnswer(resp, &latest); err != nil {
		return "", err
	}
	if !caddyVersionRE.MatchString(latest.Version) {
		return "", fmt.Errorf("%q isn't a version", latest.Version)
	}
	return latest.Version, nil
}

// fixesVulnerability is whether from has a known vulnerability that to doesn't.
func fixesVulnerability(from, to string) (bool, error) {
	before, err := vulnerabilities(from)
	if err != nil || len(before) == 0 {
		return false, err
	}
	after, err := vulnerabilities(to)
	if err != nil {
		return false, err
	}
	for id := range before {
		if !after[id] {
			return true, nil
		}
	}
	return false, nil
}

// vulnerabilities is the IDs of the ones known in a version of Caddy, from the OSV database.
func vulnerabilities(version string) (map[string]bool, error) {
	question, _ := json.Marshal(map[string]any{
		"version": strings.TrimPrefix(version, "v"),
		"package": map[string]string{"name": caddyModule, "ecosystem": "Go"},
	})
	resp, err := caddyCheckHTTP.Post(vulnerabilitiesURL, "application/json", bytes.NewReader(question))
	if err != nil {
		return nil, err
	}
	var answer struct {
		Vulns []struct{ ID string }
	}
	if err := readAnswer(resp, &answer); err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, vulnerability := range answer.Vulns {
		known[vulnerability.ID] = true
	}
	return known, nil
}

func readAnswer(resp *http.Response, into any) error {
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", resp.Request.URL.Host, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, largestCaddyAnswer)).Decode(into); err != nil {
		return fmt.Errorf("%s: %v", resp.Request.URL.Host, err)
	}
	return nil
}

// ---- going back when the new one doesn't work ----

// errCaddyWentBack: the new Caddy didn't work, and the old one is running again.
var errCaddyWentBack = errors.New("so nook put the old one back. It won't try this version again by itself")

// errNoNewerCaddy: the build server can be a little behind a release. The next check tries again.
var errNoNewerCaddy = errors.New("caddyserver.com doesn't have a newer Caddy")

// noteCaddyUpdate puts how an update went in the last system check: it isn't waiting any more, or why it still is.
func noteCaddyUpdate(err error) {
	if errors.Is(err, errNoNewerCaddy) {
		return
	}
	s := ReadSystemStatus()
	i := slices.IndexFunc(s.Packages, func(p SystemPackage) bool { return p.CaddyBuild })
	if i < 0 {
		return
	}
	if err != nil {
		s.Packages[i].Problem, s.Packages[i].WentBack = err.Error(), errors.Is(err, errCaddyWentBack)
	} else {
		if s.Packages[i].Security {
			s.Security--
		}
		s.Packages = slices.Delete(s.Packages, i, i+1)
	}
	writeSystemStatus(s)
}

// startNewCaddy restarts Caddy onto the build just swapped in. If that doesn't start, or doesn't answer where the
// old one did, the old one comes back.
func (h *Host) startNewCaddy(answeredBefore bool) error {
	failure := ""
	if err := h.restartCaddyIfValid(); err != nil {
		h.say("%v", err)
		failure = "the new Caddy didn't start"
	} else if answeredBefore && !caddyAnswersSoon() {
		failure = "the new Caddy started but didn't answer"
	}
	if failure == "" {
		return nil
	}
	if err := putOldCaddyBack(); err != nil {
		return fmt.Errorf("%s, and the old one couldn't be put back: %v", failure, err)
	}
	if err := h.restartCaddyNow(); err != nil {
		return fmt.Errorf("%s. nook put the old one back, but that didn't start either: %v", failure, err)
	}
	h.say("the old Caddy is running again")
	return fmt.Errorf("%s, %w", failure, errCaddyWentBack)
}

func putOldCaddyBack() error {
	bin, err := caddyBinary()
	if err != nil {
		return err
	}
	return os.Rename(bin+oldCaddySuffix, bin)
}

func caddyBinary() (string, error) {
	bin, err := exec.LookPath("caddy")
	if err != nil {
		return "", errors.New("caddy isn't installed")
	}
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		bin = real
	}
	return bin, nil
}

func caddyAnswers() bool {
	resp, err := caddyProbeHTTP.Get(caddyProbeURL)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

func caddyAnswersSoon() bool {
	for deadline := time.Now().Add(caddyAnswerWait); time.Now().Before(deadline); time.Sleep(caddyAnswerEvery) {
		if caddyAnswers() {
			return true
		}
	}
	return false
}
