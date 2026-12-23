package calendar

import (
	"context"
	"fmt"

	"github.com/jwaechter/atrium/internal/platform/auth"
	platformsearch "github.com/jwaechter/atrium/internal/platform/search"
)

// Search finds manual course events matching query in visible courses.
func (s *Service) Search(ctx context.Context, p auth.Principal, query string, limit int) ([]platformsearch.Result, error) {
	if limit <= 0 {
		return []platformsearch.Result{}, nil
	}
	scope, ids, err := platformsearch.AccessibleCourses(ctx, s.courses, p)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []platformsearch.Result{}, nil
	}
	pattern := platformsearch.LikePattern(query)
	args := make([]any, 0, len(ids)+3)
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, pattern, pattern, limit)
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, course_id, title, description
		 FROM calendar_events
		 WHERE course_id IN (`+platformsearch.Placeholders(len(ids))+`)
		   AND (LOWER(title) LIKE ? ESCAPE '\' OR LOWER(description) LIKE ? ESCAPE '\')
		 ORDER BY updated_at DESC, id DESC LIMIT ?`), args...)
	if err != nil {
		return nil, fmt.Errorf("calendar: search: %w", err)
	}
	defer func() { _ = rows.Close() }()
	results := make([]platformsearch.Result, 0, limit)
	for rows.Next() {
		var id, courseID, title, description string
		if err := rows.Scan(&id, &courseID, &title, &description); err != nil {
			return nil, fmt.Errorf("calendar: scan search: %w", err)
		}
		ref := scope[courseID]
		results = append(results, platformsearch.Result{
			Type: "event", ID: id, Title: title,
			Snippet: platformsearch.Snippet(description, query),
			URL:     "/courses/" + courseID + "/calendar", CourseID: courseID, CourseTitle: ref.Title,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("calendar: iterate search: %w", err)
	}
	return results, nil
}
