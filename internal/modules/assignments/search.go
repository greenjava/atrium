package assignments

import (
	"context"
	"fmt"

	"github.com/jwaechter/atrium/internal/platform/auth"
	platformsearch "github.com/jwaechter/atrium/internal/platform/search"
)

// Search finds assignments matching query in courses visible to the caller.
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
	args = append(args, pattern, pattern, limit*4)
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, course_id, title, description
		 FROM assignments
		 WHERE course_id IN (`+platformsearch.Placeholders(len(ids))+`)
		   AND (LOWER(title) LIKE ? ESCAPE '\' OR LOWER(description) LIKE ? ESCAPE '\')
		 ORDER BY updated_at DESC, id DESC LIMIT ?`), args...)
	if err != nil {
		return nil, fmt.Errorf("assignments: search: %w", err)
	}
	var candidates []struct {
		id, courseID, title, description string
	}
	for rows.Next() {
		var candidate struct {
			id, courseID, title, description string
		}
		if err := rows.Scan(&candidate.id, &candidate.courseID, &candidate.title, &candidate.description); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("assignments: scan search: %w", err)
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("assignments: iterate search: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("assignments: close search: %w", err)
	}
	results := make([]platformsearch.Result, 0, limit)
	for _, candidate := range candidates {
		if len(results) >= limit {
			break
		}
		ref := scope[candidate.courseID]
		if !ref.CanManage && s.groupAccess != nil {
			allowed, err := s.groupAccess.CanAccessContent(ctx, p.UserID, candidate.courseID, "assignment", candidate.id)
			if err != nil {
				return nil, err
			}
			if !allowed {
				continue
			}
		}
		results = append(results, platformsearch.Result{
			Type: "assignment", ID: candidate.id, Title: candidate.title,
			Snippet: platformsearch.Snippet(candidate.description, query),
			URL:     "/courses/" + candidate.courseID, CourseID: candidate.courseID, CourseTitle: ref.Title,
		})
	}
	return results, nil
}
