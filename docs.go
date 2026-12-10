// Package nook holds what the binaries embed from the repo's root: the docs a server serves for the
// version it runs (internal/web/docs.go).
package nook

import _ "embed"

//go:embed README.md
var README string
