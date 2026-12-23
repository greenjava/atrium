// Package directory defines cross-module read contracts for user info.
package directory

import (
	"context"
	"errors"
)

// ErrUserNotFound is returned when a user cannot be found.
var ErrUserNotFound = errors.New("directory: user not found")

// UserRef is a lightweight user reference shared between modules.
type UserRef struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
}

// Users is the user lookup contract consumed by other modules.
type Users interface {
	FindByEmail(ctx context.Context, email string) (UserRef, error)
	ByIDs(ctx context.Context, ids []string) (map[string]UserRef, error)
}
