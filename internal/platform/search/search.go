// Package search defines the cross-module search contract and helpers.
package search

import (
	"context"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/courseaccess"
)

const (
	MinQueryRunes = 2
	MaxQueryRunes = 100
	DefaultLimit  = 20
	MaxLimit      = 50
	maxSnippet    = 180
)

// ErrCourseListingUnavailable indicates a module's course checker cannot list
// accessible courses for search scoping.
var ErrCourseListingUnavailable = errors.New("search: course listing is not available")

// Result is one search hit rendered by the host UI.
type Result struct {
	Type        string `json:"type"`
	ID          string `json:"id"`
	Title       string `json:"title"`
	Snippet     string `json:"snippet,omitempty"`
	URL         string `json:"url"`
	CourseID    string `json:"course_id,omitempty"`
	CourseTitle string `json:"course_title,omitempty"`
}

// Provider searches one module's content.
type Provider interface {
	Search(ctx context.Context, p auth.Principal, query string, limit int) ([]Result, error)
}

// NormalizeQuery trims and validates a search query.
func NormalizeQuery(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	count := utf8.RuneCountInString(trimmed)
	return trimmed, count >= MinQueryRunes && count <= MaxQueryRunes
}

// LikePattern builds a lowercase substring LIKE pattern with wildcard escaping.
// Queries using it must declare ESCAPE '\'.
func LikePattern(query string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(strings.TrimSpace(query)))
	return "%" + escaped + "%"
}

// Placeholders returns n comma-separated SQL placeholders.
func Placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// AccessibleCourses resolves the courses visible to the principal when the
// checker supports course listing.
func AccessibleCourses(ctx context.Context, checker courseaccess.Checker, p auth.Principal) (map[string]courseaccess.CourseRef, []string, error) {
	lister, ok := checker.(courseaccess.CourseLister)
	if !ok {
		return nil, nil, ErrCourseListingUnavailable
	}
	courses, err := lister.AccessibleCourses(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	scope := make(map[string]courseaccess.CourseRef, len(courses))
	ids := make([]string, 0, len(courses))
	for _, course := range courses {
		if _, exists := scope[course.ID]; exists {
			continue
		}
		scope[course.ID] = course
		ids = append(ids, course.ID)
	}
	sort.Strings(ids)
	return scope, ids, nil
}

// Snippet collapses whitespace and returns a bounded excerpt around the query.
func Snippet(text, query string) string {
	clean := strings.Join(strings.Fields(text), " ")
	if clean == "" {
		return ""
	}
	runes := []rune(clean)
	if len(runes) <= maxSnippet {
		return clean
	}
	index := strings.Index(strings.ToLower(clean), strings.ToLower(strings.TrimSpace(query)))
	if index < 0 {
		return string(runes[:maxSnippet]) + "…"
	}
	prefixRunes := utf8.RuneCountInString(clean[:index])
	start := prefixRunes - maxSnippet/3
	if start < 0 {
		start = 0
	}
	end := start + maxSnippet
	if end > len(runes) {
		end = len(runes)
		start = end - maxSnippet
		if start < 0 {
			start = 0
		}
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}
