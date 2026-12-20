// Package auth handles signup, login, sessions and password resets.
package auth

import (
	"context"
	"time"
)

const (
	SessionTTL = 30 * 24 * time.Hour
	resetTTL   = time.Hour
)

type Signup struct {
	Email, Password, Handle, DisplayName, Locale string
}

type Repository interface {
	CreateUser(ctx context.Context, email, hash, handle, name, locale string) (string, error)
	// UserByEmail returns core.ErrNotFound for unknown emails; hash is "" for social-only accounts.
	UserByEmail(ctx context.Context, email string) (id, hash string, err error)
	CreateSession(ctx context.Context, tokenHash []byte, userID string, exp time.Time) error
	SessionUser(ctx context.Context, tokenHash []byte) (string, error)
	DeleteSession(ctx context.Context, tokenHash []byte) error
	CreateReset(ctx context.Context, tokenHash []byte, userID string, exp time.Time) error
	ConsumeReset(ctx context.Context, tokenHash []byte) (string, error)
	// SetPassword also logs the user out everywhere.
	SetPassword(ctx context.Context, userID, hash string) error
}

type Mailer interface {
	Send(to, subject, body string) error
}
