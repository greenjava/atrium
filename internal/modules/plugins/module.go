// Package plugins exposes installed WebAssembly plugins through the HTTP API.
package plugins

import (
	"embed"
	"fmt"

	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/module"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:          "plugins",
		Version:     "0.1.0",
		Description: "WebAssembly plugin runtime, actions, event hooks and settings",
	}
}

// Migrations returns this module's SQL migrations.
func Migrations() []database.Migration {
	raw, err := migrationsFS.ReadFile("migrations/0001_settings.sql")
	if err != nil {
		panic(fmt.Sprintf("plugins: read migration 0001: %v", err))
	}
	return []database.Migration{{Module: "plugins", Version: 1, Name: "settings", SQL: string(raw)}}
}
