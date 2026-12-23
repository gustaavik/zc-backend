// Package postgres implements oauth.Repository.
package postgres

import (
	"context"
	"errors"
	"time"

	"zencial/internal/core"
	invitespg "zencial/internal/invites/postgres"
	"zencial/internal/oauth"
	"zencial/internal/platform/pg"
)

type Repo struct{ DB pg.DB }

var _ oauth.Repository = Repo{}

func (r Repo) SaveState(ctx context.Context, s oauth.State) error {
	_, err := r.DB.Exec(ctx, `with old as (delete from oauth_states where expires_at < now())
		insert into oauth_states (state, provider, verifier, nonce, link_user, next, expires_at, invite, app_challenge)
		values ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, s.State, s.Provider, s.Verifier, s.Nonce, s.LinkUser, s.Next, s.ExpiresAt, s.Invite, s.AppChallenge)
	return err
}

func (r Repo) TakeState(ctx context.Context, state, provider string) (s oauth.State, err error) {
	err = r.DB.QueryRow(ctx, `delete from oauth_states where state = $1 and provider = $2 and expires_at > now()
		returning state, provider, verifier, nonce, link_user, next, expires_at, invite, app_challenge`, state, provider).
		Scan(&s.State, &s.Provider, &s.Verifier, &s.Nonce, &s.LinkUser, &s.Next, &s.ExpiresAt, &s.Invite, &s.AppChallenge)
	return
}

func (r Repo) SaveAppCode(ctx context.Context, code string, c oauth.AppCode, expires time.Time) error {
	_, err := r.DB.Exec(ctx, `with old as (delete from oauth_app_codes where expires_at < now())
		insert into oauth_app_codes (code, session, challenge, provider, subject, link_user, expires_at) values ($1, $2, $3, $4, $5, $6, $7)`,
		code, c.Session, c.Challenge, c.Provider, c.Subject, c.LinkUser, expires)
	return err
}

func (r Repo) TakeAppCode(ctx context.Context, code string) (c oauth.AppCode, err error) {
	err = r.DB.QueryRow(ctx, `delete from oauth_app_codes where code = $1 and expires_at > now()
		returning session, challenge, provider, subject, link_user`, code).Scan(&c.Session, &c.Challenge, &c.Provider, &c.Subject, &c.LinkUser)
	return
}

func (r Repo) IdentityUser(ctx context.Context, provider, subject string) (id string, err error) {
	err = r.DB.QueryRow(ctx, `select user_id from oauth_identities where provider = $1 and subject = $2`, provider, subject).Scan(&id)
	return
}

func (r Repo) AddIdentity(ctx context.Context, provider, subject, user string) error {
	_, err := r.DB.Exec(ctx, `insert into oauth_identities (provider, subject, user_id) values ($1, $2, $3)`, provider, subject, user)
	return err
}

func (r Repo) ClaimIdentity(ctx context.Context, provider, subject, user string) (owner string, err error) {
	if _, err = r.DB.Exec(ctx, `insert into oauth_identities (provider, subject, user_id) values ($1, $2, $3)
		on conflict (provider, subject) do nothing`, provider, subject, user); err != nil {
		return
	}
	return r.IdentityUser(ctx, provider, subject)
}

func (r Repo) MarkVerified(ctx context.Context, user string) error {
	_, err := r.DB.Exec(ctx, `update users set verified_at = coalesce(verified_at, now()) where id = $1`, user)
	return err
}

func (r Repo) UserByEmail(ctx context.Context, email string) (id string, hasPassword bool, err error) {
	err = r.DB.QueryRow(ctx, `select id, password_hash is not null from users where email = $1`, email).Scan(&id, &hasPassword)
	return
}

var errHandleTaken = errors.New("handle taken")

func (r Repo) CreateUser(ctx context.Context, email, handle, name, invite string) (string, bool, error) {
	var id string
	err := r.DB.Tx(ctx, func(tx pg.DB) error {
		var inv *string
		if invite != "" {
			i, err := invitespg.Claim(ctx, tx, invite)
			if err != nil {
				return err
			}
			inv = &i
		}
		err := tx.QueryRow(ctx, `insert into users (email, handle, display_name, email_verified_at, invite_id) values ($1, $2, $3, now(), $4)
			on conflict (handle) do nothing returning id`, email, handle, name, inv).Scan(&id)
		if errors.Is(err, core.ErrNotFound) {
			return errHandleTaken // rolls back the invite use too
		}
		return err
	})
	if errors.Is(err, errHandleTaken) {
		return "", false, nil
	}
	return id, err == nil, err
}
