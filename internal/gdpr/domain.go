// Package gdpr implements data export (Art. 15/20) and account erasure (Art. 17).
package gdpr

import (
	"context"
	"io"
	"time"

	"zencial/internal/core"
)

// Grace is how long a deleted account is kept, hidden, in case its owner changes their mind.
const Grace = 7 * 24 * time.Hour

// StoredMedia is one of the user's uploaded files.
type StoredMedia struct{ ID, Key, Mime string }

type Account struct {
	Handle, Email, Locale string
	OpenOrders            bool
	Waiting               bool // asked to be deleted
}

// Waiting is an account that will be deleted.
type Waiting struct {
	User        core.UserRef // with the real name, even when others don't see it
	Email       string
	RequestedAt time.Time
}

type Repository interface {
	// Documents names the export documents; Document renders one as JSON.
	// The export is a dump of the user's own rows, so it is shaped by the database on purpose.
	Documents() []string
	Document(ctx context.Context, name, user string) ([]byte, error)
	Media(ctx context.Context, user string) ([]StoredMedia, error)
	Account(ctx context.Context, user string) (Account, error)
	IsAdmin(ctx context.Context, user string) (bool, error)
	// RequestDeletion hides the account, logs it out everywhere and forgets its (already ended) membership.
	RequestDeletion(ctx context.Context, user string) error
	Waiting(ctx context.Context) ([]Waiting, error)
	// Purge deletes the accounts that asked before then, except those with an open order. Their files go to the media trash.
	Purge(ctx context.Context, before time.Time) (int64, error)
	// BlobKeys lists every stored object of the user's media, so they can be deleted before the rows.
	BlobKeys(ctx context.Context, user string) ([]string, error)
	// DeleteUser removes the account. Completed orders stay (bookkeeping) without the user link.
	DeleteUser(ctx context.Context, user string) error
}

// Billing ends what the user pays for.
type Billing interface {
	Close(ctx context.Context, user string) error
}

type Mailer interface {
	Send(to, subject, body string) error
}

// Archive receives the export, one file at a time (a zip in the HTTP adapter).
type Archive interface {
	Add(name string, r io.Reader, compress bool) error
}
