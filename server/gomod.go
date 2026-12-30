// Package gomod carries go.mod into the binary, so the server can tell which
// of the modules it is built from it asks for itself.
package gomod

import _ "embed"

//go:embed go.mod
var File string
