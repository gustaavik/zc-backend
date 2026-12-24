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

// pollWinner is the answer with the most votes in a post's poll; all of them if it's a tie.
func pollWinner(post string) string {
	return `(select string_agg(l.options[c.choice + 1], ', ' order by c.choice) from polls l
		join (select choice, rank() over (order by count(*) desc) as place from poll_votes where post_id = ` + post + ` group by choice) c on c.place = 1
		where l.post_id = ` + post + `)`
}

func (r Repo) Insert(ctx context.Context, userID, actorID, kind, subjectType, subjectID string) (name, url string, err error) {
	err = r.DB.QueryRow(ctx, `with n as (insert into notifications (user_id, actor_id, kind, subject_type, subject_id)
			select $1, $2, $3, $4, $5 where not `+pg.Blocked("$1", "$2")+` and ($3 not in ('reaction', 'event_invite', 'community_invite') or not exists (select 1 from notifications
				where user_id = $1 and actor_id = $2 and kind = $3 and subject_id = $5 and created_at > now() - interval '1 day'))
			returning 1)
		select case when $3 = 'poll_result' then coalesce(`+pollWinner("$5")+`, '') else display_name end,
			coalesce((select '/c/' || slug from communities where $4 = 'community' and id = $5), '/u/' || handle) from users where id = $2 and exists (select 1 from n)`, userID, actorID, kind, subjectType, subjectID).
		Scan(&name, &url)
	return
}

func (r Repo) List(ctx context.Context, userID string, p core.Page) ([]notifications.Notification, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (n notifications.Notification, err error) {
		var actor pg.NullUser
		err = row.Scan(append([]any{&n.ID, &n.Kind, &n.SubjectType, &n.SubjectID, &n.CreatedAt, &n.Read, &n.Winner, &n.Slug}, actor.Dest()...)...)
		n.Actor = actor.Ref()
		return
	}, `select n.id, n.kind, n.subject_type, n.subject_id, n.created_at, n.read_at is not null,
		case when n.kind = 'poll_result' then `+pollWinner("n.subject_id")+` end,
		(select slug from communities where n.subject_type = 'community' and id = n.subject_id), `+pg.UserCols("u")+`
		from notifications n left join users u on u.id = n.actor_id
		where n.user_id = $1 and not `+pg.Blocked("n.actor_id", "$1")+` and ($2::uuid is null or n.id < $2) order by n.id desc limit $3`, userID, p.Before, p.Limit)
}

func (r Repo) MarkAllRead(ctx context.Context, userID string) error {
	_, err := r.DB.Exec(ctx, `update notifications set read_at = now() where user_id = $1 and read_at is null`, userID)
	return err
}
