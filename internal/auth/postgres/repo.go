// Package postgres implements auth.Repository.
package postgres

import (
	"context"
	"time"

	"zencial/internal/auth"
	"zencial/internal/core"
	invitespg "zencial/internal/invites/postgres"
	"zencial/internal/platform/pg"
)

type Repo struct{ DB pg.DB }

var _ auth.Repository = Repo{}

func (r Repo) CreateUser(ctx context.Context, email, hash, handle, name, locale, invite string) (id string, err error) {
	err = r.DB.Tx(ctx, func(tx pg.DB) error {
		var inv *string
		if invite != "" {
			i, err := invitespg.Claim(ctx, tx, invite)
			if err != nil {
				return err
			}
			inv = &i
		}
		return tx.QueryRow(ctx, `insert into users (email, password_hash, handle, display_name, locale, invite_id)
			values ($1, $2, $3, $4, $5, $6) returning id`, email, hash, handle, name, locale, inv).Scan(&id)
	})
	return
}

func (r Repo) UserByEmail(ctx context.Context, email string) (id, hash string, err error) {
	err = r.DB.QueryRow(ctx, `select id, coalesce(password_hash, '') from users where email = $1`, email).Scan(&id, &hash)
	return
}

func (r Repo) CreateSession(ctx context.Context, h []byte, userID string, exp time.Time) error {
	// Every login sweeps all expired sessions, so those of people who never come back go too.
	// shortcut: no index on expires_at; add one if sessions grow past ~100k rows.
	// Logging in also cancels a requested account deletion.
	n, err := r.DB.Exec(ctx, `with old as (delete from sessions where expires_at < now()),
		back as (update users set deletion_requested_at = null where id = $2 and deletion_requested_at is not null and not `+pg.Revoked("users")+`)
		insert into sessions (token_hash, user_id, expires_at)
		select $1, id, $3 from users where id = $2 and not `+pg.Revoked("users"), h, userID, exp)
	if err == nil && n == 0 {
		return core.Invalid("access_revoked")
	}
	return err
}

func (r Repo) SessionUser(ctx context.Context, h []byte) (id string, err error) {
	err = r.DB.QueryRow(ctx, `select s.user_id from sessions s join users u on u.id = s.user_id
		where s.token_hash = $1 and s.expires_at > now() and not `+pg.Revoked("u"), h).Scan(&id)
	return
}

func (r Repo) DeleteSession(ctx context.Context, h []byte) error {
	_, err := r.DB.Exec(ctx, `delete from sessions where token_hash = $1`, h)
	return err
}

func (r Repo) CreateReset(ctx context.Context, h []byte, userID string, exp time.Time) error {
	_, err := r.DB.Exec(ctx, `with old as (delete from password_resets where expires_at < now())
		insert into password_resets (token_hash, user_id, expires_at) values ($1, $2, $3)`, h, userID, exp)
	return err
}

func (r Repo) ConsumeReset(ctx context.Context, h []byte) (id string, err error) {
	err = r.DB.QueryRow(ctx, `delete from password_resets where token_hash = $1 and expires_at > now() returning user_id`, h).Scan(&id)
	return
}

func (r Repo) CreateVerification(ctx context.Context, h []byte, userID string, exp time.Time) error {
	_, err := r.DB.Exec(ctx, `with old as (delete from email_verifications where expires_at < now())
		insert into email_verifications (token_hash, user_id, expires_at) values ($1, $2, $3)`, h, userID, exp)
	return err
}

// ConsumeVerification also drops the user's other links, which are no longer needed.
func (r Repo) ConsumeVerification(ctx context.Context, h []byte) error {
	var id string
	return r.DB.QueryRow(ctx, `with t as (delete from email_verifications where token_hash = $1 and expires_at > now() returning user_id),
		u as (update users set email_verified_at = coalesce(email_verified_at, now()) where id = (select user_id from t)),
		rest as (delete from email_verifications where user_id = (select user_id from t) and token_hash <> $1)
		select user_id from t`, h).Scan(&id)
}

func (r Repo) EmailStatus(ctx context.Context, userID string) (email string, verified bool, err error) {
	err = r.DB.QueryRow(ctx, `select email, email_verified_at is not null from users where id = $1`, userID).Scan(&email, &verified)
	return
}

func (r Repo) SetPassword(ctx context.Context, userID, hash string) error {
	_, err := r.DB.Exec(ctx, `with u as (update users set password_hash = $2 where id = $1)
		delete from sessions where user_id = $1`, userID, hash)
	return err
}
