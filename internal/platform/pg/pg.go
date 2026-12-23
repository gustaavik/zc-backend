// Package pg is the Postgres plumbing the repositories share. DB wraps a pool or a
// transaction and turns driver errors into core errors, so no pgx type leaks upward.
package pg

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/core"
)

type querier interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type DB struct{ q querier }

func New(pool *pgxpool.Pool) DB { return DB{pool} }

// Row is a single result row; Scan returns core errors (no row → core.ErrNotFound).
type Row interface{ Scan(dest ...any) error }

type row struct{ pgx.Row }

func (r row) Scan(dest ...any) error { return Err(r.Row.Scan(dest...)) }

func (d DB) QueryRow(ctx context.Context, sql string, args ...any) Row {
	return row{d.q.QueryRow(ctx, sql, args...)}
}

// Exec runs a statement and returns the number of rows it touched.
func (d DB) Exec(ctx context.Context, sql string, args ...any) (int64, error) {
	tag, err := d.q.Exec(ctx, sql, args...)
	return tag.RowsAffected(), Err(err)
}

// Tx runs fn in a transaction (a savepoint when already inside one).
func (d DB) Tx(ctx context.Context, fn func(DB) error) error {
	return Err(pgx.BeginFunc(ctx, d.q, func(tx pgx.Tx) error { return fn(DB{tx}) }))
}

// List scans every row with scan. It returns an empty, non-nil slice when there are none.
func List[T any](ctx context.Context, d DB, scan func(Row) (T, error), sql string, args ...any) ([]T, error) {
	rows, err := d.q.Query(ctx, sql, args...)
	if err != nil {
		return nil, Err(err)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, Err(err)
		}
		out = append(out, v)
	}
	return out, Err(rows.Err())
}

// Strings lists a single text/uuid column.
func Strings(ctx context.Context, d DB, sql string, args ...any) ([]string, error) {
	return List(ctx, d, func(r Row) (s string, err error) { return s, r.Scan(&s) }, sql, args...)
}

// Err maps driver errors to core errors; anything else passes through.
func Err(err error) error {
	var pg *pgconn.PgError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pgx.ErrNoRows):
		return core.ErrNotFound
	case errors.As(err, &pg) && pg.Code == "23505":
		switch pg.ConstraintName { // forms with several fields need to say which one
		case "users_email_key":
			return core.Conflict("email_taken")
		case "users_handle_key":
			return core.Conflict("handle_taken")
		case "communities_slug_key":
			return core.Conflict("slug_taken")
		}
		return core.Conflict("taken")
	case errors.As(err, &pg) && (pg.Code == "23514" || pg.Code == "23503" || pg.Code == "22P02" || pg.Code == "22001"):
		return core.Invalid("invalid")
	}
	return err
}
