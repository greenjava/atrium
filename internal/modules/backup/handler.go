// Package backup exposes owner-only instance backup downloads.
package backup

import (
	"context"
	"io"
	"net/http"

	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/module"
)

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:          "backup",
		Version:     "0.1.0",
		Description: "Instance backups and restore tooling",
	}
}

// Migrations returns no database migrations for this module.
func Migrations() []database.Migration { return nil }

// Creator writes a complete backup archive to w and records an audit event.
type Creator interface {
	CreateBackup(ctx context.Context, orgID, actorID string, w io.Writer) error
}

// Handler exposes the backup download endpoint.
type Handler struct {
	creator Creator
}

// NewHandler returns a backup HTTP handler.
func NewHandler(creator Creator) *Handler {
	return &Handler{creator: creator}
}

// RegisterRoutes registers backup routes wrapped by mw.
func (h *Handler) RegisterRoutes(mux *http.ServeMux, mw func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/admin/backup", mw(http.HandlerFunc(h.download)))
}
