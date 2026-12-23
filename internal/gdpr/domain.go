// Package gdpr implements data export (Art. 15/20) and account erasure (Art. 17).
package gdpr

import (
	"context"
	"io"
)

// StoredMedia is one of the user's uploaded files.
type StoredMedia struct{ ID, Key, Mime string }

type Repository interface {
	// Documents names the export documents; Document renders one as JSON.
	// The export is a dump of the user's own rows, so it is shaped by the database on purpose.
	Documents() []string
	Document(ctx context.Context, name, user string) ([]byte, error)
	Media(ctx context.Context, user string) ([]StoredMedia, error)
	Account(ctx context.Context, user string) (handle string, openOrders bool, err error)
	// BlobKeys lists every stored object of the user's media, so they can be deleted before the rows.
	BlobKeys(ctx context.Context, user string) ([]string, error)
	// DeleteUser removes the account. Completed orders stay (bookkeeping) without the user link.
	DeleteUser(ctx context.Context, user string) error
}

// Billing ends what the user pays for.
type Billing interface {
	Close(ctx context.Context, user string) error
}

// Archive receives the export, one file at a time (a zip in the HTTP adapter).
type Archive interface {
	Add(name string, r io.Reader, compress bool) error
}
