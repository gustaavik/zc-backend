// Package push sends Web Push notifications to users who are not online.
package push

import "context"

type Subscription struct{ Endpoint, P256dh, Auth string }

type Repository interface {
	Save(ctx context.Context, user string, s Subscription) error
	Delete(ctx context.Context, user, endpoint string) error
	ForUser(ctx context.Context, user string) ([]Subscription, error)
	Forget(ctx context.Context, endpoint string) error
	Locale(ctx context.Context, user string) (string, error)
}

// Presence says whether the user has the app open, in which case live delivery is enough.
type Presence interface {
	Online(userID string) bool
}

// Sender delivers one notification to one device. gone means the subscription has expired.
type Sender interface {
	Send(ctx context.Context, s Subscription, n Notification) (gone bool, err error)
}

type Notification struct{ Title, Body, URL string }
