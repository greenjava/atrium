package forums

import (
	"context"
	"fmt"

	"github.com/jwaechter/atrium/internal/platform/auth"
	platformsearch "github.com/jwaechter/atrium/internal/platform/search"
)

// Search finds discussion titles and bodies in courses visible to the caller.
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
		`SELECT d.id, f.id, f.course_id, d.title, d.body
		 FROM forum_discussions d
		 JOIN forums f ON f.id = d.forum_id
		 WHERE f.course_id IN (`+platformsearch.Placeholders(len(ids))+`)
		   AND (LOWER(d.title) LIKE ? ESCAPE '\' OR LOWER(d.body) LIKE ? ESCAPE '\')
		 ORDER BY d.updated_at DESC, d.id DESC LIMIT ?`), args...)
	if err != nil {
		return nil, fmt.Errorf("forums: search: %w", err)
	}
	var candidates []struct {
		id, forumID, courseID, title, body string
	}
	for rows.Next() {
		var candidate struct {
			id, forumID, courseID, title, body string
		}
		if err := rows.Scan(&candidate.id, &candidate.forumID, &candidate.courseID, &candidate.title, &candidate.body); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("forums: scan search: %w", err)
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("forums: iterate search: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("forums: close search: %w", err)
	}
	results := make([]platformsearch.Result, 0, limit)
	for _, candidate := range candidates {
		if len(results) >= limit {
			break
		}
		ref := scope[candidate.courseID]
		if !ref.CanManage && s.groupAccess != nil {
			allowed, err := s.groupAccess.CanAccessContent(ctx, p.UserID, candidate.courseID, "forum", candidate.forumID)
			if err != nil {
				return nil, err
			}
			if !allowed {
				continue
			}
		}
		results = append(results, platformsearch.Result{
			Type: "discussion", ID: candidate.id, Title: candidate.title,
			Snippet: platformsearch.Snippet(candidate.body, query),
			URL:     "/courses/" + candidate.courseID + "/forums", CourseID: candidate.courseID, CourseTitle: ref.Title,
		})
	}
	return results, nil
}
