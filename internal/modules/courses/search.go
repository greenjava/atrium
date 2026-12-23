package courses

import (
	"context"
	"fmt"
	"strings"

	"github.com/jwaechter/atrium/internal/platform/auth"
	platformsearch "github.com/jwaechter/atrium/internal/platform/search"
)

// Search finds accessible courses and their resources matching query.
func (s *Service) Search(ctx context.Context, p auth.Principal, query string, limit int) ([]platformsearch.Result, error) {
	if limit <= 0 {
		return []platformsearch.Result{}, nil
	}
	summaries, err := s.List(ctx, p)
	if err != nil {
		return nil, err
	}
	results := make([]platformsearch.Result, 0, limit)
	needle := strings.ToLower(strings.TrimSpace(query))
	ids := make([]string, 0, len(summaries))
	titles := make(map[string]string, len(summaries))
	for _, summary := range summaries {
		ids = append(ids, summary.ID)
		titles[summary.ID] = summary.Title
		if len(results) >= limit {
			continue
		}
		if !strings.Contains(strings.ToLower(summary.Title), needle) &&
			!strings.Contains(strings.ToLower(summary.Summary), needle) {
			continue
		}
		results = append(results, platformsearch.Result{
			Type: "course", ID: summary.ID, Title: summary.Title,
			Snippet: platformsearch.Snippet(summary.Summary, query),
			URL:     "/courses/" + summary.ID, CourseID: summary.ID, CourseTitle: summary.Title,
		})
	}
	if len(ids) == 0 || len(results) >= limit {
		return results, nil
	}
	pattern := platformsearch.LikePattern(query)
	args := make([]any, 0, len(ids)+4)
	for _, id := range ids {
		args = append(args, id)
	}
	remaining := limit - len(results)
	args = append(args, pattern, pattern, pattern, remaining)
	rows, err := s.db.QueryContext(ctx, s.db.Rebind(
		`SELECT r.id, r.course_id, r.title, r.content, r.url
		 FROM resources r
		 WHERE r.course_id IN (`+platformsearch.Placeholders(len(ids))+`)
		   AND (LOWER(r.title) LIKE ? ESCAPE '\' OR LOWER(r.content) LIKE ? ESCAPE '\' OR LOWER(r.url) LIKE ? ESCAPE '\')
		 ORDER BY r.updated_at DESC, r.id DESC LIMIT ?`), args...)
	if err != nil {
		return nil, fmt.Errorf("courses: search resources: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, courseID, title, content, rawURL string
		if err := rows.Scan(&id, &courseID, &title, &content, &rawURL); err != nil {
			return nil, fmt.Errorf("courses: scan resource search: %w", err)
		}
		snippetSource := content
		if strings.TrimSpace(snippetSource) == "" {
			snippetSource = rawURL
		}
		results = append(results, platformsearch.Result{
			Type: "resource", ID: id, Title: title,
			Snippet: platformsearch.Snippet(snippetSource, query),
			URL:     "/courses/" + courseID, CourseID: courseID, CourseTitle: titles[courseID],
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("courses: iterate resource search: %w", err)
	}
	return results, nil
}
