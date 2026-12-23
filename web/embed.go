// Package web embeds the built single-page application.
package web

import "embed"

// dist contains the production frontend build (see web/package.json).
//
//go:embed all:dist
var dist embed.FS
