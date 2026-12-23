// Package groupaccess defines the contract for group-restricted course content.
package groupaccess

import "context"

// Checker reports whether a user may access group-restricted content.
type Checker interface {
	CanAccessContent(ctx context.Context, userID, courseID, contentType, contentID string) (bool, error)
}

// NopChecker allows all content.
type NopChecker struct{}

// CanAccessContent implements Checker.
func (NopChecker) CanAccessContent(context.Context, string, string, string, string) (bool, error) {
	return true, nil
}
