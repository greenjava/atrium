// Package auth carries the authenticated request context.
package auth

import (
	"context"

	"github.com/jwaechter/atrium/internal/platform/authz"
)

// Principal is the authenticated user and active organization membership.
type Principal struct {
	UserID      string
	OrgID       string
	Email       string
	DisplayName string
	Role        authz.Role
	CSRFToken   string
}

type ctxKey struct{}

// With stores p in ctx.
func With(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// From retrieves the principal from ctx.
func From(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(Principal)
	return p, ok
}
