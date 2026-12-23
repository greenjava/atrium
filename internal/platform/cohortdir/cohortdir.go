// Package cohortdir defines the cohort member lookup contract used by courses.
package cohortdir

import (
	"context"
	"errors"
)

// ErrNotFound is returned when a cohort does not exist in the organization.
var ErrNotFound = errors.New("cohortdir: cohort not found")

// Directory resolves cohort members.
type Directory interface {
	MemberIDs(ctx context.Context, orgID, cohortID string) ([]string, error)
}
