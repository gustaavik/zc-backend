// Package postgres implements moderation.Repository.
package postgres

import (
	"context"

	"zencial/internal/moderation"
	"zencial/internal/platform/pg"
)

type Repo struct{ DB pg.DB }

var _ moderation.Repository = Repo{}

func (r Repo) Create(ctx context.Context, reporter, stype, sid, reason string) error {
	_, err := r.DB.Exec(ctx, `insert into reports (reporter_id, subject_type, subject_id, reason) values ($1, $2, $3, $4)`,
		reporter, stype, sid, reason)
	return err
}

// preview finds text, author handle and link for report r's subject, whatever its type.
const preview = `left join lateral (
	select p.body, u.handle::text, '/p/' || p.id from posts p join users u on u.id = p.author_id where r.subject_type = 'post' and p.id = r.subject_id
	union all select c.body, u.handle::text, '/p/' || c.post_id from comments c join users u on u.id = c.author_id where r.subject_type = 'comment' and c.id = r.subject_id
	union all select l.title || E'\n' || l.description, u.handle::text, '/marketplace/' || l.id from listings l join users u on u.id = l.seller_id where r.subject_type = 'listing' and l.id = r.subject_id
	union all select e.title || E'\n' || e.description, u.handle::text, '/events/' || e.id from events e join users u on u.id = e.host_id where r.subject_type = 'event' and e.id = r.subject_id
	union all select c.name || E'\n' || c.description, u.handle::text, '/c/' || c.slug from communities c join users u on u.id = c.owner_id where r.subject_type = 'community' and c.id = r.subject_id
	union all select u.display_name || E'\n' || u.bio, u.handle::text, '/u/' || u.handle from users u where r.subject_type = 'user' and u.id = r.subject_id
	union all select m.body, u.handle::text, null from messages m join users u on u.id = m.sender_id where r.subject_type = 'message' and m.id = r.subject_id
) s(text, author, link) on true`

func (r Repo) Open(ctx context.Context) ([]moderation.Report, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (x moderation.Report, err error) {
		var text, author, link *string
		dest := append([]any{&x.ID, &x.SubjectType, &x.SubjectID, &x.Reason, &x.CreatedAt}, pg.UserDest(&x.Reporter)...)
		if err = row.Scan(append(dest, &text, &author, &link)...); err == nil && author != nil {
			x.Subject = &moderation.Preview{Text: *text, Author: *author, Link: link}
		}
		return
	}, `select r.id, r.subject_type, r.subject_id, r.reason, r.created_at, `+pg.UserCols("ru")+`, s.text, s.author, s.link
		from reports r join users ru on ru.id = r.reporter_id `+preview+`
		where r.status = 'open' order by r.created_at limit 100`)
}

func (r Repo) Subject(ctx context.Context, id string) (stype, sid string, err error) {
	err = r.DB.QueryRow(ctx, `select subject_type, subject_id from reports where id = $1`, id).Scan(&stype, &sid)
	return
}

var remove = map[string]string{
	"post":      `update posts set deleted_at = now() where id = $1`,
	"comment":   `delete from comments where id = $1`,
	"listing":   `delete from listings where id = $1 and not exists (select 1 from order_state o where o.listing_id = listings.id and o.status in ('pending', 'paid', 'shipped'))`,
	"event":     `delete from events where id = $1`,
	"community": `delete from communities where id = $1`,
	"message":   `delete from messages where id = $1`,
}

func (r Repo) Remove(ctx context.Context, stype, sid string) error {
	q, ok := remove[stype]
	if !ok {
		return nil
	}
	_, err := r.DB.Exec(ctx, q, sid)
	return err
}

func (r Repo) Close(ctx context.Context, stype, sid, by, status string) error {
	_, err := r.DB.Exec(ctx, `update reports set status = $3, resolved_by = $2 where subject_type = $4 and subject_id = $1 and status = 'open'`,
		sid, by, status, stype)
	return err
}

func (r Repo) IsAdmin(ctx context.Context, user string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select is_admin from users where id = $1`, user).Scan(&ok)
	return
}
