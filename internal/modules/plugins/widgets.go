package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/authz"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
	"github.com/jwaechter/atrium/internal/platform/plugin"
)

// WidgetView is a validated widget document ready for host rendering.
type WidgetView struct {
	PluginID   string                 `json:"plugin_id"`
	PluginName string                 `json:"plugin_name"`
	WidgetID   string                 `json:"widget_id"`
	Slot       string                 `json:"slot"`
	Title      string                 `json:"title"`
	Elements   []plugin.WidgetElement `json:"elements"`
}

// SetCourseAccess configures the course access checker used for course widgets.
func (s *Service) SetCourseAccess(checker courseaccess.Checker) {
	s.courses = checker
}

// SetLogger configures the service logger.
func (s *Service) SetLogger(logger *slog.Logger) {
	if logger != nil {
		s.logger = logger
	}
}

// DashboardWidgets returns validated widgets for the dashboard slot.
func (s *Service) DashboardWidgets(ctx context.Context, p auth.Principal, locale string) []WidgetView {
	return s.widgetsFor(ctx, p, "dashboard", locale, "/api/v1/widgets/dashboard", nil)
}

// AdminWidgets returns validated widgets for the owner-only admin slot.
func (s *Service) AdminWidgets(ctx context.Context, p auth.Principal, locale string) ([]WidgetView, error) {
	if !authz.Can(p.Role, authz.CapOrgManage) {
		return nil, ErrForbidden
	}
	return s.widgetsFor(ctx, p, "admin", locale, "/api/v1/widgets/admin", nil), nil
}

// InvokeAction invokes a plugin action while enforcing admin-widget action
// ownership under the same runtime lock used for the invocation.
func (s *Service) InvokeAction(ctx context.Context, p auth.Principal, pluginID, action string, req plugin.ActionRequest) (json.RawMessage, error) {
	return s.runtime.InvokeActionAuthorized(ctx, pluginID, action, req, func(info plugin.Info) error {
		if actionRequiresOwner(info, action) && !authz.Can(p.Role, authz.CapOrgManage) {
			return ErrForbidden
		}
		return nil
	})
}

func actionRequiresOwner(info plugin.Info, action string) bool {
	if info.Status != plugin.StatusLoaded {
		return false
	}
	for _, widget := range info.Widgets {
		if widget.Slot == "admin" && widget.Action == action {
			return true
		}
	}
	return false
}

// CourseWidgets returns validated widgets for a course the principal can access.
func (s *Service) CourseWidgets(ctx context.Context, p auth.Principal, courseID, locale string) ([]WidgetView, error) {
	if s.courses == nil {
		return nil, errors.New("plugins: course access checker is not configured")
	}
	ref, err := s.courses.CheckAccess(ctx, p, courseID)
	if err != nil {
		return nil, err
	}
	if !ref.CanManage && !ref.Enrolled {
		return nil, courseaccess.ErrForbidden
	}
	extra := map[string]string{"course_id": ref.ID, "course_title": ref.Title}
	return s.widgetsFor(ctx, p, "course", locale, "/api/v1/courses/"+courseID+"/widgets", extra), nil
}

func (s *Service) widgetsFor(ctx context.Context, p auth.Principal, slot, locale, requestPath string, extra map[string]string) []WidgetView {
	views := make([]WidgetView, 0)
	for _, info := range s.runtime.List() {
		if info.Status != plugin.StatusLoaded {
			continue
		}
		for _, widget := range info.Widgets {
			if widget.Slot != slot {
				continue
			}
			query := map[string]string{"slot": slot, "widget_id": widget.ID}
			for key, value := range extra {
				query[key] = value
			}
			raw, err := s.runtime.InvokeAction(ctx, info.ID, widget.Action, plugin.ActionRequest{
				Method: http.MethodGet,
				Path:   requestPath,
				Query:  query,
				Locale: locale,
				User: plugin.UserContext{
					ID: p.UserID, Email: p.Email, DisplayName: p.DisplayName,
					OrgID: p.OrgID, Role: string(p.Role),
				},
			})
			if err != nil {
				s.logger.Warn("plugin widget invocation failed", "plugin", info.ID, "widget", widget.ID, "error", err)
				continue
			}
			doc, err := plugin.ParseWidgetDocument(raw)
			if err != nil {
				s.logger.Warn("plugin widget output is invalid", "plugin", info.ID, "widget", widget.ID, "error", err)
				continue
			}
			title := strings.TrimSpace(doc.Title)
			if title == "" {
				title = strings.TrimSpace(widget.Title)
			}
			if title == "" {
				title = info.Name
			}
			views = append(views, WidgetView{
				PluginID: info.ID, PluginName: info.Name, WidgetID: widget.ID,
				Slot: slot, Title: title, Elements: doc.Elements,
			})
		}
	}
	return views
}
