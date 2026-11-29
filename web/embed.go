// Package web holds the browser UI that ships inside the binary.
//
// The assets are compiled in with go:embed rather than read from disk: the
// deployment unit is one static binary (see docs/parity.md on deployment),
// and embedding removes the "web/ directory missing or stale next to the
// binary" failure mode entirely.
//
// This file lives in web/ because go:embed patterns are resolved relative to
// the source file and may not contain "..", so the package that owns the
// assets is the only package that can embed them.
package web

import "embed"

// FS is the embedded copy of this directory, rooted here: the UI's entry point
// is "index.html", which is what http.FileServerFS serves for "/".
//
// Every asset must be listed explicitly. A pattern such as all:. would also
// embed this source file, and the HTTP layer would then serve it.
//
//go:embed index.html
var FS embed.FS
