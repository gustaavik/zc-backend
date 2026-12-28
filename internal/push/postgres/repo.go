// Package postgres implements push.Repository.
package postgres

import (
	"context"

	"zencial/internal/platform/pg"
	"zencial/internal/push"
)

type Repo struct{ DB pg.DB }

var _ push.Repository = Repo{}

func (r Repo) Save(ctx context.Context, user string, s push.Subscription) error {
	_, err := r.DB.Exec(ctx, `insert into push_subscriptions (endpoint, user_id, p256dh, auth) values ($1, $2, $3, $4)
		on conflict (endpoint) do update set user_id = excluded.user_id, p256dh = excluded.p256dh, auth = excluded.auth`,
		s.Endpoint, user, s.P256dh, s.Auth)
	return err
}

func (r Repo) Delete(ctx context.Context, user, endpoint string) error {
	_, err := r.DB.Exec(ctx, `delete from push_subscriptions where endpoint = $1 and user_id = $2`, endpoint, user)
	return err
}

func (r Repo) ForUser(ctx context.Context, user string) ([]push.Subscription, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (s push.Subscription, err error) {
		return s, row.Scan(&s.Endpoint, &s.P256dh, &s.Auth)
	}, `select endpoint, p256dh, auth from push_subscriptions
		where user_id = (select id from users where id = $1 and deletion_requested_at is null and not `+pg.Revoked("users")+`)`, user)
}

func (r Repo) Forget(ctx context.Context, endpoint string) error {
	_, err := r.DB.Exec(ctx, `delete from push_subscriptions where endpoint = $1`, endpoint)
	return err
}

func (r Repo) Locale(ctx context.Context, user string) (locale string, err error) {
	err = r.DB.QueryRow(ctx, `select locale from users where id = $1`, user).Scan(&locale)
	return
}
