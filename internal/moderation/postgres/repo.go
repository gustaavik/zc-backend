// Package postgres implements moderation.Repository.
package postgres

import (
	"context"
	"errors"

	"zencial/internal/core"
	"zencial/internal/moderation"
	"zencial/internal/platform/pg"
)

type Repo struct{ pg.DB } // embedded for IsAdmin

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
	union all select case when m.ciphertext is null then m.body else '[end-to-end encrypted]' end, u.handle::text, null from messages m join users u on u.id = m.sender_id where r.subject_type = 'message' and m.id = r.subject_id
) s(text, author, link) on true`

func (r Repo) Open(ctx context.Context) ([]moderation.Report, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (x moderation.Report, err error) {
		var text, author, link, authorID *string
		var revoked bool
		dest := append([]any{&x.ID, &x.SubjectType, &x.SubjectID, &x.Reason, &x.CreatedAt}, pg.UserDest(&x.Reporter)...)
		if err = row.Scan(append(dest, &text, &author, &link, &authorID, &revoked)...); err == nil && authorID != nil {
			x.Subject = &moderation.Preview{Text: *text, Author: *author, Link: link, AuthorID: *authorID, Revoked: revoked}
		}
		return
	}, `select r.id, r.subject_type, r.subject_id, r.reason, r.created_at, `+pg.UserCols("ru")+`, s.text, s.author, s.link, au.id, au.access_revoked_at is not null
		from reports r join users ru on ru.id = r.reporter_id `+preview+`
		left join users au on au.handle = s.author::citext
		where r.status = 'open' order by r.created_at limit 100`)
}

func (r Repo) Subject(ctx context.Context, id string) (stype, sid string, err error) {
	err = r.DB.QueryRow(ctx, `select subject_type, subject_id from reports where id = $1`, id).Scan(&stype, &sid)
	return
}

// removeMedia deletes the media shown with a subject, returning its storage keys.
var removeMedia = map[string]string{
	"post":    `select id from media where id in (select media_id from post_media where post_id = $1)`,
	"listing": `select id from media where id in (select media_id from listing_media where listing_id = $1)`,
	"message": `select media_id from messages where id = $1 and media_id is not null`,
}

var remove = map[string]string{
	"post":      `with l as (delete from polls where post_id = $1) update posts set deleted_at = now() where id = $1`,
	"comment":   `delete from comments where id = $1`,
	"listing":   `delete from listings where id = $1 and not exists (select 1 from order_state o where o.listing_id = listings.id and o.status in ('pending', 'paid', 'shipped'))`,
	"event":     `delete from events where id = $1`,
	"community": `delete from communities where id = $1`,
	"message":   `delete from messages where id = $1`,
}

func (r Repo) Remove(ctx context.Context, stype, sid string) (keys []string, err error) {
	q, ok := remove[stype]
	if !ok {
		return nil, core.Invalid("cannot_remove") // e.g. a user: nothing here deletes accounts
	}
	err = r.DB.Tx(ctx, func(tx pg.DB) error {
		if mq, ok := removeMedia[stype]; ok {
			if keys, err = pg.Strings(ctx, tx, `with gone as (delete from media where id in (`+mq+`) returning key, out_key, poster_key)
				select k from gone, unnest(array[key, out_key, poster_key]) k where k is not null`, sid); err != nil {
				return err
			}
		}
		if stype == "listing" { // the posts announcing it go too, as when the seller deletes it
			if _, err := tx.Exec(ctx, `update posts set deleted_at = now() where listing_id = $1 and deleted_at is null`, sid); err != nil {
				return err
			}
		}
		n, err := tx.Exec(ctx, q, sid)
		if err == nil && n == 0 && stype == "listing" {
			return core.Conflict("orders_open") // rolls back the rest too
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return keys, nil
}

func (r Repo) Close(ctx context.Context, stype, sid, by, status string) error {
	_, err := r.DB.Exec(ctx, `update reports set status = $3, resolved_by = $2 where subject_type = $4 and subject_id = $1 and status = 'open'`,
		sid, by, status, stype)
	return err
}

// authorOf finds who is answerable for each kind of subject.
var authorOf = map[string]string{
	"post":      `select author_id from posts where id = $1`,
	"comment":   `select author_id from comments where id = $1`,
	"listing":   `select seller_id from listings where id = $1`,
	"event":     `select host_id from events where id = $1`,
	"community": `select owner_id from communities where id = $1`,
	"message":   `select sender_id from messages where id = $1`,
	"user":      `select $1::uuid`,
}

func (r Repo) Parties(ctx context.Context, stype, sid string) (author *moderation.Contact, notices []moderation.Notice, err error) {
	if q, ok := authorOf[stype]; ok {
		var c moderation.Contact
		err = r.DB.QueryRow(ctx, `select email::text, locale from users where id = (`+q+`)`, sid).Scan(&c.Email, &c.Locale)
		if err == nil {
			author = &c
		} else if !errors.Is(err, core.ErrNotFound) {
			return nil, nil, err
		}
	}
	notices, err = pg.List(ctx, r.DB, func(row pg.Row) (n moderation.Notice, err error) {
		err = row.Scan(&n.Email, &n.Locale, &n.Reason)
		return
	}, `select u.email::text, u.locale, r.reason from reports r join users u on u.id = r.reporter_id
		where r.subject_type = $1 and r.subject_id = $2 and r.status = 'open' order by r.created_at`, stype, sid)
	return author, notices, err
}

func (r Repo) SetAccess(ctx context.Context, user string, revoked bool) (c moderation.Contact, err error) {
	err = r.DB.QueryRow(ctx, `update users set access_revoked_at = case when $2 then now() end
		where id = $1 and (access_revoked_at is not null) <> $2 returning email::text, locale`, user, revoked).Scan(&c.Email, &c.Locale)
	return
}
