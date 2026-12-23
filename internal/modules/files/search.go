package files

import (
	"context"
	"fmt"

	"github.com/jwaechter/atrium/internal/platform/auth"
	platformsearch "github.com/jwaechter/atrium/internal/platform/search"
)

// Search finds course files matching query in courses visible to the caller.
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
	args := make([]any, 0, len(ids)+4)
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, pattern, pattern, pattern, limit)
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT id, course_id, title, description, file_name
		 FROM course_files
		 WHERE course_id IN (`+platformsearch.Placeholders(len(ids))+`)
		   AND (LOWER(title) LIKE ? ESCAPE '\' OR LOWER(description) LIKE ? ESCAPE '\' OR LOWER(file_name) LIKE ? ESCAPE '\')
		 ORDER BY created_at DESC, id DESC LIMIT ?`), args...)
	if err != nil {
		return nil, fmt.Errorf("files: search: %w", err)
	}
	defer func() { _ = rows.Close() }()
	results := make([]platformsearch.Result, 0, limit)
	for rows.Next() {
		var id, courseID, title, description, fileName string
		if err := rows.Scan(&id, &courseID, &title, &description, &fileName); err != nil {
			return nil, fmt.Errorf("files: scan search: %w", err)
		}
		ref := scope[courseID]
		snippetSource := description
		if len(description) == 0 {
			snippetSource = fileName
		}
		results = append(results, platformsearch.Result{
			Type: "file", ID: id, Title: title,
			Snippet: platformsearch.Snippet(snippetSource, query),
			URL:     "/courses/" + courseID + "/files", CourseID: courseID, CourseTitle: ref.Title,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("files: iterate search: %w", err)
	}
	return results, nil
}
