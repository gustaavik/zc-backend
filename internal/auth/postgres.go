package auth

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type PG struct{ DB *pgxpool.Pool }

func (p PG) CreateUser(ctx context.Context, email, hash, handle, name, locale string) (id string, err error) {
	err = p.DB.QueryRow(ctx, `insert into users (email, password_hash, handle, display_name, locale)
		values ($1, $2, $3, $4, $5) returning id`, email, hash, handle, name, locale).Scan(&id)
	return
}

func (p PG) UserByEmail(ctx context.Context, email string) (id, hash string, err error) {
	err = p.DB.QueryRow(ctx, `select id, coalesce(password_hash, '') from users where email = $1`, email).Scan(&id, &hash)
	return
}

func (p PG) CreateSession(ctx context.Context, h []byte, userID string, exp time.Time) error {
	_, err := p.DB.Exec(ctx, `insert into sessions (token_hash, user_id, expires_at) values ($1, $2, $3)`, h, userID, exp)
	return err
}

func (p PG) SessionUser(ctx context.Context, h []byte) (id string, err error) {
	err = p.DB.QueryRow(ctx, `select user_id from sessions where token_hash = $1 and expires_at > now()`, h).Scan(&id)
	return
}

func (p PG) DeleteSession(ctx context.Context, h []byte) error {
	_, err := p.DB.Exec(ctx, `delete from sessions where token_hash = $1`, h)
	return err
}

func (p PG) CreateReset(ctx context.Context, h []byte, userID string, exp time.Time) error {
	_, err := p.DB.Exec(ctx, `insert into password_resets (token_hash, user_id, expires_at) values ($1, $2, $3)`, h, userID, exp)
	return err
}

func (p PG) ConsumeReset(ctx context.Context, h []byte) (id string, err error) {
	err = p.DB.QueryRow(ctx, `delete from password_resets where token_hash = $1 and expires_at > now() returning user_id`, h).Scan(&id)
	return
}

// SetPassword also logs the user out everywhere.
func (p PG) SetPassword(ctx context.Context, userID, hash string) error {
	_, err := p.DB.Exec(ctx, `with u as (update users set password_hash = $2 where id = $1)
		delete from sessions where user_id = $1`, userID, hash)
	return err
}
