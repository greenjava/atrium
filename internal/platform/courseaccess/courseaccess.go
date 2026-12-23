// Package courseaccess defines the cross-module course authorization contract.
package courseaccess

import (
	"context"
	"errors"

	"github.com/jwaechter/atrium/internal/platform/auth"
)

// Sentinel errors returned by Checker implementations.
var (
	ErrNotFound  = errors.New("courseaccess: not found")
	ErrForbidden = errors.New("courseaccess: forbidden")
)

// CourseRef is a lightweight course reference with caller access flags.
type CourseRef struct {
	ID        string
	OrgID     string
	Title     string
	CanManage bool
	Enrolled  bool
}

// Checker checks whether a principal can access a course.
type Checker interface {
	CheckAccess(ctx context.Context, p auth.Principal, courseID string) (CourseRef, error)
}

// CourseLister enumerates courses visible to a principal. It is optional on
// Checker implementations and used by cross-module search scoping.
type CourseLister interface {
	AccessibleCourses(ctx context.Context, p auth.Principal) ([]CourseRef, error)
}
