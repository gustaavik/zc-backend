// Package postgres implements moderation.Repository.
package postgres

import (
	"context"
	"errors"
	"strings"

	"zencial/internal/core"
	"zencial/internal/moderation"
	"zencial/internal/platform/pg"
)

type Repo struct{ pg.DB } // embedded for IsAdmin

var _ moderation.Repository = Repo{}

func (r Repo) Create(ctx context.Context, reporter, stype, sid, reason string) error {
	author, ok := authorOf[stype]
	if !ok {
		return core.Invalid("invalid")
	}
	_, err := r.DB.Exec(ctx, `insert into reports (subject_id, reporter_id, subject_type, reason, author_id) values ($1, $2, $3, $4, (`+author+`))`,
		sid, reporter, stype, reason)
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
	}, `select r.id, r.subject_type, r.subject_id, r.reason, r.created_at, `+pg.UserCols("ru")+`, s.text, s.author, s.link, au.id, `+pg.Revoked("au")+`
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
	"user":      `select id from users where id = $1`,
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

const addSanction = `insert into sanctions (user_id, by_id, kind, reason, note, until) values ($1, $2, $3, $4, $5, $6)`

func (r Repo) Suspend(ctx context.Context, by, user string, x moderation.Sanction) (c moderation.Contact, err error) {
	err = r.DB.Tx(ctx, func(tx pg.DB) error {
		if err := tx.QueryRow(ctx, `update users set access_revoked_at = now(), access_revoked_until = $2, name_hidden = $3
			where id = $1 and not `+pg.Revoked("users")+` returning email::text, locale`, user, x.Until, x.Reason == "name").Scan(&c.Email, &c.Locale); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, addSanction, user, by, x.Kind, x.Reason, x.Note, x.Until)
		return err
	})
	return
}

func (r Repo) Restore(ctx context.Context, by, user string) error {
	return r.DB.Tx(ctx, func(tx pg.DB) error {
		n, err := tx.Exec(ctx, `update users set access_revoked_at = null, access_revoked_until = null, name_hidden = false
			where id = $1 and `+pg.Revoked("users"), user)
		if err == nil && n == 0 {
			err = core.ErrNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, addSanction, user, by, "restored", "", "", nil)
		return err
	})
}

func contact(ctx context.Context, db pg.DB, user string) (c moderation.Contact, err error) {
	err = db.QueryRow(ctx, `select email::text, locale from users where id = $1`, user).Scan(&c.Email, &c.Locale)
	return
}

func (r Repo) Warn(ctx context.Context, by, user string, x moderation.Sanction) (moderation.Contact, error) {
	if _, err := r.DB.Exec(ctx, addSanction, user, by, x.Kind, x.Reason, x.Note, nil); err != nil {
		return moderation.Contact{}, err
	}
	return contact(ctx, r.DB, user)
}

func (r Repo) Rename(ctx context.Context, by, user, handle, name string, x moderation.Sanction) (c moderation.Contact, err error) {
	err = r.DB.Tx(ctx, func(tx pg.DB) error {
		var was string
		// ::text because citext would miss a change of only upper or lower case
		if err := tx.QueryRow(ctx, `update users set handle = $2::text, display_name = $3::text
			where id = $1 and (handle::text, display_name) is distinct from ($2::text, $3::text)
			returning email::text, locale, old.display_name || ' (@' || old.handle::text || ')'`, user, handle, name).Scan(&c.Email, &c.Locale, &was); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, addSanction, user, by, x.Kind, x.Reason, strings.TrimSpace(was+" → "+x.NewName+"\n"+x.Note), nil)
		return err
	})
	return
}

// openOrder is true when listing id (a column) is being bought: it has to stay until the order is done.
func openOrder(id string) string {
	return `exists (select 1 from order_state o where o.listing_id = ` + id + ` and o.status in ('pending', 'paid', 'shipped'))`
}

func (r Repo) RemoveAll(ctx context.Context, by, user string) (keys []string, author moderation.Contact, notices map[string][]moderation.Notice, err error) {
	notices = map[string][]moderation.Notice{}
	err = r.DB.Tx(ctx, func(tx pg.DB) error {
		if author, err = contact(ctx, tx, user); err != nil {
			return err
		}
		// Files first, while the posts and listings still say which they are. Event covers go with the hourly cleanup.
		if keys, err = pg.Strings(ctx, tx, `with gone as (delete from media where owner_id = $1 and id in (
				select pm.media_id from post_media pm join posts p on p.id = pm.post_id where p.author_id = $1
				union select lm.media_id from listing_media lm join listings l on l.id = lm.listing_id
					where l.seller_id = $1 and not `+openOrder("l.id")+`) returning key, out_key, poster_key)
			select k from gone, unnest(array[key, out_key, poster_key]) k where k is not null`, user); err != nil {
			return err
		}
		for _, q := range []string{
			`delete from polls where post_id in (select id from posts where author_id = $1)`,
			`update posts set deleted_at = now() where author_id = $1 and deleted_at is null and (listing_id is null or not ` + openOrder("listing_id") + `)`,
			`delete from comments where author_id = $1`,
			`delete from listings where seller_id = $1 and not ` + openOrder("listings.id"),
			`delete from events where host_id = $1`,
		} {
			if _, err := tx.Exec(ctx, q, user); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, addSanction, user, by, "content_removed", "", "", nil); err != nil {
			return err
		}
		type settled struct {
			stype string
			moderation.Notice
		}
		ns, err := pg.List(ctx, tx, func(row pg.Row) (n settled, err error) {
			return n, row.Scan(&n.stype, &n.Email, &n.Locale, &n.Reason)
		}, `with r as (update reports r set status = 'resolved', resolved_by = $2 where author_id = $1 and status = 'open' and case subject_type
				when 'post' then exists (select 1 from posts p where p.id = r.subject_id and p.deleted_at is not null)
				when 'listing' then not exists (select 1 from listings l where l.id = r.subject_id)
				else subject_type in ('comment', 'event') end
				returning subject_type, reporter_id, reason)
			select r.subject_type, u.email::text, u.locale, r.reason from r join users u on u.id = r.reporter_id`, user, by)
		for _, n := range ns {
			notices[n.stype] = append(notices[n.stype], n.Notice)
		}
		return err
	})
	return
}

func (r Repo) History(ctx context.Context, user string) (h moderation.History, err error) {
	if err = r.DB.QueryRow(ctx, `select `+pg.Revoked("u")+`, u.access_revoked_until from users u where u.id = $1`, user).Scan(&h.Revoked, &h.Until); err != nil {
		return
	}
	if !h.Revoked {
		h.Until = nil // one that has ended
	}
	if h.Sanctions, err = pg.List(ctx, r.DB, func(row pg.Row) (x moderation.Sanction, err error) {
		var by pg.NullUser
		err = row.Scan(append([]any{&x.Kind, &x.Reason, &x.Note, &x.Until, &x.CreatedAt}, by.Dest()...)...)
		x.By = by.Ref()
		return
	}, `select s.kind, s.reason, s.note, s.until, s.created_at, `+pg.UserCols("u")+`
		from sanctions s left join users u on u.id = s.by_id where s.user_id = $1 order by s.id desc limit 100`, user); err != nil {
		return
	}
	h.Reports, err = pg.List(ctx, r.DB, func(row pg.Row) (x moderation.PastReport, err error) {
		return x, row.Scan(&x.SubjectType, &x.Reason, &x.Status, &x.CreatedAt)
	}, `select subject_type, reason, status, created_at from reports where author_id = $1 order by id desc limit 100`, user)
	return
}

func (r Repo) Suspended(ctx context.Context) ([]moderation.Suspended, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (x moderation.Suspended, err error) {
		// The real name last, over the one UserCols may hide.
		return x, row.Scan(append(pg.UserDest(&x.User), &x.Until, &x.Reason, &x.User.Handle, &x.User.DisplayName)...)
	}, `select `+pg.UserCols("u")+`, u.access_revoked_until,
		coalesce((select s.reason from sanctions s where s.user_id = u.id and s.kind = 'suspension' order by s.id desc limit 1), ''),
		u.handle, u.display_name from users u where `+pg.Revoked("u")+` order by u.access_revoked_at desc limit 200`)
}
