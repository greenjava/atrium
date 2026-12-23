// Package search aggregates cross-module search results through platform
// provider contracts.
package search

import (
	"context"
	"sort"
	"strings"

	"github.com/jwaechter/atrium/internal/platform/auth"
	"github.com/jwaechter/atrium/internal/platform/database"
	"github.com/jwaechter/atrium/internal/platform/module"
	platformsearch "github.com/jwaechter/atrium/internal/platform/search"
)

// Manifest returns the module manifest.
func Manifest() module.Manifest {
	return module.Manifest{
		ID:          "search",
		Version:     "0.1.0",
		Description: "Cross-module course content search",
	}
}

// Migrations returns this module's SQL migrations (none).
func Migrations() []database.Migration { return nil }

// Service aggregates results from registered search providers.
type Service struct {
	providers []platformsearch.Provider
}

// NewService returns a search service over the given providers.
func NewService(providers ...platformsearch.Provider) *Service {
	filtered := make([]platformsearch.Provider, 0, len(providers))
	for _, provider := range providers {
		if provider != nil {
			filtered = append(filtered, provider)
		}
	}
	return &Service{providers: filtered}
}

// Query runs the query against every provider, deduplicates and ranks results.
func (s *Service) Query(ctx context.Context, p auth.Principal, query string, limit int) ([]platformsearch.Result, error) {
	if limit <= 0 {
		limit = platformsearch.DefaultLimit
	}
	if limit > platformsearch.MaxLimit {
		limit = platformsearch.MaxLimit
	}
	combined := make([]platformsearch.Result, 0)
	seen := map[string]bool{}
	for _, provider := range s.providers {
		results, err := provider.Search(ctx, p, query, limit)
		if err != nil {
			return nil, err
		}
		for _, result := range results {
			key := result.Type + ":" + result.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			combined = append(combined, result)
		}
	}
	rankResults(combined, query)
	if len(combined) > limit {
		combined = combined[:limit]
	}
	return combined, nil
}

var typeOrder = map[string]int{
	"course": 0, "assignment": 1, "quiz": 2, "announcement": 3,
	"discussion": 4, "file": 5, "scorm": 6, "event": 7, "resource": 8,
}

func rankResults(results []platformsearch.Result, query string) {
	needle := strings.ToLower(strings.TrimSpace(query))
	titleScore := func(title string) int {
		lower := strings.ToLower(title)
		switch {
		case lower == needle:
			return 0
		case strings.HasPrefix(lower, needle):
			return 1
		case strings.Contains(lower, needle):
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(results, func(i, j int) bool {
		left, right := results[i], results[j]
		if sl, sr := titleScore(left.Title), titleScore(right.Title); sl != sr {
			return sl < sr
		}
		if tl, tr := typeOrder[left.Type], typeOrder[right.Type]; tl != tr {
			return tl < tr
		}
		if ll, lr := strings.ToLower(left.Title), strings.ToLower(right.Title); ll != lr {
			return ll < lr
		}
		return left.ID < right.ID
	})
}
