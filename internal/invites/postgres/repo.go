// Package postgres implements invites.Repository, and Claim for the features that create accounts.
package postgres

import (
	"context"
	"errors"

	"zencial/internal/core"
	"zencial/internal/invites"
	"zencial/internal/platform/pg"
)

type Repo struct{ pg.DB } // embedded for IsAdmin

var _ invites.Repository = Repo{}

// Claim uses up one signup on the invite and returns its id; core.Invalid("invite_invalid") when it can't be used.
// Call it in the transaction that creates the user, so a failed signup gives the use back.
func Claim(ctx context.Context, tx pg.DB, code string) (id string, err error) {
	err = tx.QueryRow(ctx, `update invites set uses = uses + 1
		where code = $1 and uses < max_uses and revoked_at is null and (expires_at is null or expires_at > now())
		returning id`, code).Scan(&id)
	if errors.Is(err, core.ErrNotFound) {
		return "", core.Invalid("invite_invalid")
	}
	return id, err
}

const cols = `id, code, note, max_uses, uses, expires_at, revoked_at, created_at`

func scan(row pg.Row) (x invites.Invite, err error) {
	err = row.Scan(&x.ID, &x.Code, &x.Note, &x.MaxUses, &x.Uses, &x.ExpiresAt, &x.RevokedAt, &x.CreatedAt)
	return
}

func (r Repo) List(ctx context.Context) ([]invites.Invite, error) {
	xs, err := pg.List(ctx, r.DB, scan, `select `+cols+` from invites order by created_at desc limit 200`)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(xs))
	for i, x := range xs {
		ids[i] = x.ID
	}
	type signup struct {
		invite string
		invites.Signup
	}
	ss, err := pg.List(ctx, r.DB, func(row pg.Row) (s signup, err error) {
		return s, row.Scan(append(append([]any{&s.invite}, pg.UserDest(&s.User)...), &s.Revoked, &s.User.Handle, &s.User.DisplayName)...)
		// The real name last, over the one UserCols hides: the admin needs it to decide.
	}, `select u.invite_id, `+pg.UserCols("u")+`, u.access_revoked_at is not null, u.handle, u.display_name from users u where u.invite_id = any($1::uuid[]) order by u.created_at`, ids)
	byInvite := map[string][]invites.Signup{}
	for _, s := range ss {
		byInvite[s.invite] = append(byInvite[s.invite], s.Signup)
	}
	for i := range xs {
		xs[i].Signups = byInvite[xs[i].ID]
	}
	return xs, err
}

func (r Repo) Create(ctx context.Context, by string, in invites.Invite) (invites.Invite, error) {
	return scan(r.DB.QueryRow(ctx, `insert into invites (code, note, max_uses, expires_at, created_by)
		values ($1, $2, $3, $4, nullif($5, '')::uuid) returning `+cols, in.Code, in.Note, in.MaxUses, in.ExpiresAt, by))
}

func (r Repo) Revoke(ctx context.Context, id string) error {
	n, err := r.DB.Exec(ctx, `update invites set revoked_at = coalesce(revoked_at, now()) where id = $1`, id)
	if err == nil && n == 0 {
		return core.ErrNotFound
	}
	return err
}
