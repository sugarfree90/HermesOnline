// SPDX-License-Identifier: GPL-2.0-or-later

// Package webui embeds the built frontend (web/dist, copied into ./dist by
// `make server-build`).
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the embedded frontend, or nil when only the placeholder was
// embedded (API-only build).
func FS() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil
	}
	return sub
}
