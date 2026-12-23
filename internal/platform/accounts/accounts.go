// Package accounts holds shared account-related sentinel errors.
package accounts

import "errors"

// ErrInvalidInvitation is returned when an invitation token is invalid,
// expired, already used or does not match the invited email.
var ErrInvalidInvitation = errors.New("accounts: invalid or expired invitation")
