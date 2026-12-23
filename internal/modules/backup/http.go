package backup

import (
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/httpapi"
)

func (h *Handler) download(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.From(r.Context())
	if !ok {
		httpapi.Unauthorized(w, "auth.required", "Authentication required")
		return
	}
	if !authz.Can(p.Role, authz.CapOrgManage) {
		httpapi.Forbidden(w, "forbidden", "You are not allowed to perform this action")
		return
	}
	tmp, err := os.CreateTemp("", "atrium-backup-*.atrium-backup")
	if err != nil {
		httpapi.Internal(w)
		return
	}
	name := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}()
	if err := h.creator.CreateBackup(r.Context(), p.OrgID, p.UserID, tmp); err != nil {
		httpapi.Internal(w)
		return
	}
	info, err := tmp.Stat()
	if err != nil {
		httpapi.Internal(w)
		return
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		httpapi.Internal(w)
		return
	}
	filename := "atrium-backup-" + time.Now().UTC().Format("20060102-150405") + ".atrium-backup"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, tmp) //nolint:errcheck // stream may terminate if the client disconnects
}
