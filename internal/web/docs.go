package web

import (
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/sparkstonepdx/nook"
)

// The docs for the version this server runs, as plain markdown for people and coding tools:
//
//	GET /llms.txt         the index (llmstxt.org): one link per section
//	GET /llms-full.txt    every section in one file
//	GET /docs/SLUG.md     one section
//
// They're the README's reference (from "## Sites and apps" on), the same text as the website's docs but
// matching this build. Public, like the README itself; no version number, which stays behind a login.

type docSection struct{ slug, title, summary, body string }

var (
	docsOnce     sync.Once
	docsSections []docSection
	docsFull     string

	docImageRE = regexp.MustCompile(`(?m)^\s*(!\[[^\]]*\]\([^)]*\)|<p[^>]*>\s*<img|<img)[^\n]*\n?`)
	docSlugRE  = regexp.MustCompile(`[^a-z0-9]+`)
	docLinkRE  = regexp.MustCompile(`\]\((docs/[^)]+|[A-Z-]+\.md)\)`)
)

func parseDocs(readme string) ([]docSection, string) {
	start := strings.Index(readme, "\n## Sites and apps")
	if start < 0 {
		return nil, ""
	}
	ref := docImageRE.ReplaceAllString(readme[start+1:], "")
	ref = docLinkRE.ReplaceAllString(ref, "](https://github.com/sparkstonepdx/nook/blob/main/$1)")
	var out []docSection
	for _, part := range strings.Split("\n"+ref, "\n## ")[1:] {
		title, body, _ := strings.Cut(part, "\n")
		title = strings.TrimSpace(title)
		slug := strings.Trim(docSlugRE.ReplaceAllString(strings.ToLower(title), "-"), "-")
		out = append(out, docSection{slug: slug, title: title, summary: firstSentence(body), body: "# " + title + "\n" + strings.TrimRight(body, "\n") + "\n"})
	}
	return out, "# nook docs\n\n" + strings.TrimRight(ref, "\n") + "\n"
}

// firstSentence is the section's opening line of prose, for the index.
func firstSentence(body string) string {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "|") || strings.HasPrefix(line, "```") || strings.HasPrefix(line, "-") || strings.HasPrefix(line, "<") {
			continue
		}
		if i := strings.Index(line, ". "); i > 0 {
			line = line[:i+1]
		}
		return strings.TrimSuffix(line, ":")
	}
	return ""
}

func loadDocs() {
	docsOnce.Do(func() { docsSections, docsFull = parseDocs(nook.README) })
}

func docsIndex(base string) string {
	var b strings.Builder
	b.WriteString("# nook\n\n> nook runs apps and static sites on one Debian server behind Caddy, deployed from CI with one HTTPS request. These docs match the version this server runs.\n\n")
	b.WriteString("Read the sections an app needs before building for it: Sites and apps (nook.json), Deploying, Runtime environment and Services cover most of it.\n\n## Docs\n\n")
	for _, s := range docsSections {
		b.WriteString("- [" + s.title + "](" + base + "/docs/" + s.slug + ".md)")
		if s.summary != "" {
			b.WriteString(": " + s.summary)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n## Optional\n\n- [Everything in one file](" + base + "/llms-full.txt)\n")
	return b.String()
}

// serveDocs answers the docs paths; false means the path isn't one of them.
func (s *Server) serveDocs(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if p != "/llms.txt" && p != "/llms-full.txt" && !(strings.HasPrefix(p, "/docs/") && strings.HasSuffix(p, ".md")) {
		return false
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return true
	}
	loadDocs()
	var text string
	switch p {
	case "/llms.txt":
		text = docsIndex("https://" + r.Host)
	case "/llms-full.txt":
		text = docsFull
	default:
		slug := strings.TrimSuffix(strings.TrimPrefix(p, "/docs/"), ".md")
		for _, d := range docsSections {
			if d.slug == slug {
				text = d.body
			}
		}
		if text == "" {
			http.Error(w, "no such section; see /llms.txt\n", 404)
			return true
		}
	}
	ct := "text/markdown; charset=utf-8"
	if strings.HasSuffix(p, ".txt") {
		ct = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-cache")
	if r.Method == "GET" {
		w.Write([]byte(text))
	}
	return true
}
