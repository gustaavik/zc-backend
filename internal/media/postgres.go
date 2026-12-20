package media

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

type PG struct{ DB *pgxpool.Pool }

func (p PG) Create(ctx context.Context, m Media) (id string, err error) {
	err = p.DB.QueryRow(ctx, `insert into media (owner_id, kind, status, mime, key, out_key, width, height, size_bytes)
		values ($1, $2, $3, $4, $5, nullif($6, ''), $7, $8, $9) returning id`,
		m.OwnerID, m.Kind, m.Status, m.Mime, m.Key, m.OutKey, m.Width, m.Height, m.Size).Scan(&id)
	return
}

const cols = `id, owner_id, kind, status, mime, key, coalesce(out_key, ''), coalesce(poster_key, ''), coalesce(width, 0), coalesce(height, 0), size_bytes`

func scan(row interface{ Scan(...any) error }) (m Media, err error) {
	err = row.Scan(&m.ID, &m.OwnerID, &m.Kind, &m.Status, &m.Mime, &m.Key, &m.OutKey, &m.PosterKey, &m.Width, &m.Height, &m.Size)
	return
}

func (p PG) Get(ctx context.Context, id string) (Media, error) {
	return scan(p.DB.QueryRow(ctx, `select `+cols+` from media where id = $1`, id))
}

// ClaimVideo takes one queued video. A claim older than 30 minutes is treated as a crashed worker.
func (p PG) ClaimVideo(ctx context.Context) (Media, error) {
	return scan(p.DB.QueryRow(ctx, `update media set claimed_at = now(), attempts = attempts + 1
		where id = (select id from media where status = 'processing' and kind = 'video' and attempts < 3
			and (claimed_at is null or claimed_at < now() - interval '30 minutes')
			order by created_at limit 1 for update skip locked)
		returning `+cols))
}

func (p PG) MarkReady(ctx context.Context, id, outKey, posterKey string, w, h int) error {
	_, err := p.DB.Exec(ctx, `update media set status = 'ready', out_key = $2, poster_key = $3, width = $4, height = $5 where id = $1`,
		id, outKey, posterKey, w, h)
	return err
}

// MarkFailed gives up only after the third attempt; earlier failures are retried.
func (p PG) MarkFailed(ctx context.Context, id string) error {
	_, err := p.DB.Exec(ctx, `update media set claimed_at = null,
		status = case when attempts >= 3 then 'failed' else status end where id = $1`, id)
	return err
}
