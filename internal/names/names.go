// Package names holds the naming rules shared by nook-admin and nook: app names, site folder names and hostnames.
package names

import (
	"regexp"
	"slices"
	"strings"
)

var (
	appRE      = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)
	labelRE    = `[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?`
	siteRE     = regexp.MustCompile(`^(` + labelRE + `\.)*` + labelRE + `$`)
	hostRE     = regexp.MustCompile(`^(` + labelRE + `\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
	keyRE      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	reservedRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	docsPathRE = regexp.MustCompile(`^(\./)?[A-Za-z0-9_][A-Za-z0-9._/-]{0,199}\.md$`)
	userRE     = regexp.MustCompile(`^[a-z0-9._-]{2,32}$`)
)

// App reports whether s is a valid app name (also the Linux user nook-<name>).
func App(s string) bool { return appRE.MatchString(s) }

// Reserved reports whether s can be a reserved name: what an app token can be for when it isn't an app.
func Reserved(s string) bool { return reservedRE.MatchString(s) }

// Site reports whether s is a valid site folder name: a subdomain label ("blog") or a hostname ("client.com").
func Site(s string) bool { return len(s) <= 253 && siteRE.MatchString(s) }

// Host reports whether s is a valid fully qualified hostname (at least one dot, alphabetic TLD).
func Host(s string) bool { return len(s) <= 253 && hostRE.MatchString(s) }

// EnvKey reports whether s is a valid environment variable name.
func EnvKey(s string) bool { return keyRE.MatchString(s) }

// DocsPath reports whether s can be a nook.json's "docs": a Markdown file inside its folder.
func DocsPath(s string) bool {
	return docsPathRE.MatchString(s) && !slices.Contains(strings.Split(s, "/"), "..")
}

// DashboardUser reports whether s is a valid dashboard login name.
func DashboardUser(s string) bool { return userRE.MatchString(s) }

// HostOf turns a site folder name into its hostname: no dot = subdomain of the default domain.
func HostOf(site, baseDomain string) string {
	if strings.Contains(site, ".") {
		return site
	}
	return site + "." + baseDomain
}

// ReservedEnv are set by nook for every running site and can't be overridden.
var ReservedEnv = map[string]bool{"PORT": true, "HOST": true, "SITE": true, "SITE_HOST": true, "HOME": true, "USER": true, "PATH": true, "SHELL": true, "LOGNAME": true}

// Preview turns a site and PR number into the preview site name, one level under the site's own host:
// "myapp" -> "pr-12.myapp.example.com" (baseDomain example.com), "client.com" -> "pr-12.client.com".
func Preview(site string, pr int, baseDomain string) string {
	return "pr-" + itoa(pr) + "." + strings.TrimPrefix(HostOf(site, baseDomain), "www.")
}

// LegacyPreview is the name a preview of a plain site had before nook 1.79 ("myapp-pr-12"), or "" for a hostname
// site, whose preview name didn't change. Deploys and removals clear it away.
func LegacyPreview(site string, pr int) string {
	if strings.Contains(site, ".") {
		return ""
	}
	return site + "-pr-" + itoa(pr)
}

// PreviewOf reverses Preview: "pr-12.myapp.example.com" -> ("myapp", 12) with baseDomain example.com,
// "pr-12.client.com" -> ("client.com", 12). It still reads "myapp-pr-12", the name before nook 1.79, so previews
// made then keep their env and are removed when their PR closes.
func PreviewOf(name, baseDomain string) (base string, pr int, ok bool) {
	num := func(s string) (int, bool) {
		if s == "" || len(s) > 9 {
			return 0, false
		}
		n := 0
		for _, c := range s {
			if c < '0' || c > '9' {
				return 0, false
			}
			n = n*10 + int(c-'0')
		}
		return n, n > 0
	}
	if strings.HasPrefix(name, "pr-") {
		if i := strings.IndexByte(name, '.'); i > 3 {
			if n, ok := num(name[3:i]); ok {
				base := name[i+1:]
				if sub, under := strings.CutSuffix(base, "."+baseDomain); under && baseDomain != "" && !strings.Contains(sub, ".") {
					base = sub
				}
				return base, n, true
			}
		}
	}
	if i := strings.LastIndex(name, "-pr-"); i > 0 && !strings.Contains(name, ".") {
		if n, ok := num(name[i+4:]); ok {
			return name[:i], n, true
		}
	}
	return "", 0, false
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}
