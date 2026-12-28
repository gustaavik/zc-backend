// Package auth handles signup, login, sessions, email confirmation and password resets.
package auth

import (
	"context"
	"time"
)

const (
	SessionTTL = 30 * 24 * time.Hour
	resetTTL   = time.Hour
	verifyTTL  = 48 * time.Hour
)

type Signup struct {
	Email, Password, Handle, DisplayName, Locale string
	AcceptTerms                                  bool // the user confirmed they're 15+ and accept terms and privacy policy
	Invite                                       string
}

type Repository interface {
	// CreateUser uses up one signup on invite unless it is ""; core.Invalid("invite_invalid") when it can't be used.
	CreateUser(ctx context.Context, email, hash, handle, name, locale, invite string) (string, error)
	// UserByEmail returns core.ErrNotFound for unknown emails; hash is "" for social-only accounts.
	UserByEmail(ctx context.Context, email string) (id, hash string, err error)
	// CreateSession returns core.Invalid("access_revoked") when a moderator closed the account; SessionUser then finds nobody.
	// It cancels a requested account deletion.
	CreateSession(ctx context.Context, tokenHash []byte, userID string, exp time.Time) error
	SessionUser(ctx context.Context, tokenHash []byte) (string, error)
	DeleteSession(ctx context.Context, tokenHash []byte) error
	CreateReset(ctx context.Context, tokenHash []byte, userID string, exp time.Time) error
	ConsumeReset(ctx context.Context, tokenHash []byte) (string, error)
	CreateVerification(ctx context.Context, tokenHash []byte, userID string, exp time.Time) error
	// ConsumeVerification marks the token's user's email confirmed; core.ErrNotFound for an unknown or expired token.
	ConsumeVerification(ctx context.Context, tokenHash []byte) error
	// EmailStatus returns the user's email and whether it is confirmed.
	EmailStatus(ctx context.Context, userID string) (email string, verified bool, err error)
	// SetPassword also logs the user out everywhere.
	SetPassword(ctx context.Context, userID, hash string) error
}

type Mailer interface {
	Send(to, subject, body string) error
}
