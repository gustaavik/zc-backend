// Package postgres implements notifications.Repository.
package postgres

import (
	"context"

	"zencial/internal/core"
	"zencial/internal/notifications"
	"zencial/internal/platform/pg"
)

type Repo struct{ DB pg.DB }

var _ notifications.Repository = Repo{}

func (r Repo) Insert(ctx context.Context, userID, actorID, kind, subjectType, subjectID string) (name, url string, err error) {
	err = r.DB.QueryRow(ctx, `with n as (insert into notifications (user_id, actor_id, kind, subject_type, subject_id)
			values ($1, $2, $3, $4, $5))
		select display_name, '/u/' || handle from users where id = $2`, userID, actorID, kind, subjectType, subjectID).
		Scan(&name, &url)
	return
}

func (r Repo) List(ctx context.Context, userID string, p core.Page) ([]notifications.Notification, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (n notifications.Notification, err error) {
		var actor pg.NullUser
		err = row.Scan(append([]any{&n.ID, &n.Kind, &n.SubjectType, &n.SubjectID, &n.CreatedAt, &n.Read}, actor.Dest()...)...)
		n.Actor = actor.Ref()
		return
	}, `select n.id, n.kind, n.subject_type, n.subject_id, n.created_at, n.read_at is not null, `+pg.UserCols("u")+`
		from notifications n left join users u on u.id = n.actor_id
		where n.user_id = $1 and ($2::uuid is null or n.id < $2) order by n.id desc limit $3`, userID, p.Before, p.Limit)
}

func (r Repo) MarkAllRead(ctx context.Context, userID string) error {
	_, err := r.DB.Exec(ctx, `update notifications set read_at = now() where user_id = $1 and read_at is null`, userID)
	return err
}
