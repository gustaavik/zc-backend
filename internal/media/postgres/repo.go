// Package postgres implements media.Repository.
package postgres

import (
	"context"

	"zencial/internal/media"
	"zencial/internal/platform/pg"
)

type Repo struct{ DB pg.DB }

var _ media.Repository = Repo{}

func (r Repo) Create(ctx context.Context, m media.Media) (id string, err error) {
	err = r.DB.QueryRow(ctx, `insert into media (owner_id, kind, status, mime, key, out_key, width, height, size_bytes)
		values ($1, $2, $3, $4, $5, nullif($6, ''), $7, $8, $9) returning id`,
		m.OwnerID, m.Kind, m.Status, m.Mime, m.Key, m.OutKey, m.Width, m.Height, m.Size).Scan(&id)
	return
}

const cols = `id, owner_id, kind, status, mime, key, coalesce(out_key, ''), coalesce(poster_key, ''), coalesce(width, 0), coalesce(height, 0), size_bytes`

func scan(row pg.Row) (m media.Media, err error) {
	err = row.Scan(&m.ID, &m.OwnerID, &m.Kind, &m.Status, &m.Mime, &m.Key, &m.OutKey, &m.PosterKey, &m.Width, &m.Height, &m.Size)
	return
}

func (r Repo) Get(ctx context.Context, id string) (media.Media, error) {
	return scan(r.DB.QueryRow(ctx, `select `+cols+` from media where id = $1`, id))
}

// ClaimVideo treats a claim older than 30 minutes as a crashed worker.
func (r Repo) ClaimVideo(ctx context.Context) (media.Media, error) {
	return scan(r.DB.QueryRow(ctx, `update media set claimed_at = now(), attempts = attempts + 1
		where id = (select id from media where status = 'processing' and kind = 'video' and attempts < 3
			and (claimed_at is null or claimed_at < now() - interval '30 minutes')
			order by created_at limit 1 for update skip locked)
		returning `+cols))
}

func (r Repo) MarkReady(ctx context.Context, id, outKey, posterKey string, w, h int) error {
	_, err := r.DB.Exec(ctx, `update media set status = 'ready', out_key = $2, poster_key = $3, width = $4, height = $5 where id = $1`,
		id, outKey, posterKey, w, h)
	return err
}

func (r Repo) MarkFailed(ctx context.Context, id string) error {
	_, err := r.DB.Exec(ctx, `update media set claimed_at = null,
		status = case when attempts >= 3 then 'failed' else status end where id = $1`, id)
	return err
}
