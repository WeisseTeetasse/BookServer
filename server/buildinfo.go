// Package buildinfo carries two files of the module into the binary, so every
// build has them without flags: VERSION, the release of BookServer, and
// go.mod, which tells the modules the server asks for itself from the rest.
package buildinfo

import (
	_ "embed"
	"strings"
)

//go:embed go.mod
var GoMod string

//go:embed VERSION
var version string

// Release is BookServer's version as people say it, e.g. "1.0". It is set in
// server/VERSION and nowhere else; the commit a binary was built from is a
// separate thing (main.version).
var Release = strings.TrimSpace(version)
