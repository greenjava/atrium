// Package plugins exposes installed WebAssembly plugins through the HTTP API.
package plugins

import (
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/module"
)

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:          "plugins",
		Version:     "0.1.0",
		Description: "WebAssembly plugin runtime, actions and event hooks",
	}
}

// Migrations returns this module's SQL migrations (none yet).
func Migrations() []database.Migration { return nil }
