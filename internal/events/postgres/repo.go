// Package postgres implements events.Repository.
package postgres

import (
	"context"

	"zencial/internal/events"
	"zencial/internal/platform/pg"
)

type Repo struct{ DB pg.DB }

var _ events.Repository = Repo{}

var selectEvent = `select e.id, e.title, e.description, e.location, e.starts_at, e.ends_at, e.cover_id, ` + pg.UserCols("u") + `,
	c.slug, c.name,
	(select count(*) from event_rsvps r where r.event_id = e.id and r.status = 'going'),
	(select count(*) from event_rsvps r where r.event_id = e.id and r.status = 'interested'),
	(select status from event_rsvps r where r.event_id = e.id and r.user_id = $1)
	from events e join users u on u.id = e.host_id left join communities c on c.id = e.community_id`

func scan(r pg.Row) (e events.Event, err error) {
	var slug, name *string
	dest := append([]any{&e.ID, &e.Title, &e.Description, &e.Location, &e.StartsAt, &e.EndsAt, &e.CoverID}, pg.UserDest(&e.Host)...)
	if err = r.Scan(append(dest, &slug, &name, &e.Going, &e.Interested, &e.MyRSVP)...); err == nil && slug != nil {
		e.Community = &events.CommunityRef{Slug: *slug, Name: *name}
	}
	return
}

// canSee hides events of private communities from non-members ($1 is the viewer).
const canSee = `(e.community_id is null or exists (select 1 from communities c where c.id = e.community_id and
	(c.visibility = 'public' or exists (select 1 from community_members m where m.community_id = c.id and m.user_id = $1 and m.status = 'active'))))`

func (r Repo) List(ctx context.Context, viewer string, q events.ListQuery) ([]events.Event, error) {
	where, order := ` and coalesce(e.ends_at, e.starts_at) >= now()`, `e.starts_at`
	if q.Past {
		where, order = ` and coalesce(e.ends_at, e.starts_at) < now()`, `e.starts_at desc`
	}
	if q.Mine {
		where += ` and (e.host_id = $1 or exists (select 1 from event_rsvps r where r.event_id = e.id and r.user_id = $1))`
	}
	if q.Community != "" {
		where += ` and e.community_id = $3::uuid`
	} else {
		where += ` and ($3::text = $3::text)`
	}
	if q.Q != "" {
		where += ` and e.search @@ (websearch_to_tsquery('danish', $4) || websearch_to_tsquery('english', $4))`
	} else {
		where += ` and ($4::text = $4::text)`
	}
	return pg.List(ctx, r.DB, scan, selectEvent+` where `+canSee+where+` order by `+order+` limit $2`, viewer, q.Limit, q.Community, q.Q)
}

func (r Repo) Search(ctx context.Context, viewer, q string, limit int) ([]events.Event, error) {
	return pg.List(ctx, r.DB, scan, selectEvent+` where e.search @@ (websearch_to_tsquery('danish', $2) || websearch_to_tsquery('english', $2))
		and `+canSee+` order by e.starts_at desc limit $3`, viewer, q, limit)
}

func (r Repo) Get(ctx context.Context, viewer, id string) (events.Event, error) {
	return scan(r.DB.QueryRow(ctx, selectEvent+` where e.id = $2 and `+canSee, viewer, id))
}

func (r Repo) HostID(ctx context.Context, id string) (host string, err error) {
	err = r.DB.QueryRow(ctx, `select host_id from events where id = $1`, id).Scan(&host)
	return
}

func (r Repo) IsMember(ctx context.Context, user, communityID string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select exists (select 1 from community_members where community_id = $2 and user_id = $1 and status = 'active')`,
		user, communityID).Scan(&ok)
	return
}

func (r Repo) IsAdmin(ctx context.Context, user string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select is_admin from users where id = $1`, user).Scan(&ok)
	return
}

func (r Repo) Create(ctx context.Context, host string, f events.Fields) (id string, err error) {
	err = r.DB.Tx(ctx, func(tx pg.DB) error {
		// The cover must be the host's own image.
		if err := tx.QueryRow(ctx, `insert into events (host_id, community_id, title, description, location, starts_at, ends_at, cover_id)
			values ($1, $2, $3, coalesce($4, ''), coalesce($5, ''), $6, $7,
				(select m.id from media m where m.id = $8::uuid and m.owner_id = $1 and m.kind = 'image'))
			returning id`, host, f.CommunityID, f.Title, f.Description, f.Location, f.StartsAt, f.EndsAt, f.CoverID).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `insert into event_rsvps (event_id, user_id, status) values ($1, $2, 'going')`, id, host)
		return err
	})
	return
}

func (r Repo) Update(ctx context.Context, id, host string, f events.Fields) error {
	_, err := r.DB.Exec(ctx, `update events set title = coalesce($3, title), description = coalesce($4, description),
		location = coalesce($5, location), starts_at = coalesce($6, starts_at), ends_at = coalesce($7, ends_at),
		cover_id = case when $8::text is null then cover_id when $8 = '' then null
			else (select m.id from media m where m.id = $8::uuid and m.owner_id = $1 and m.kind = 'image') end
		where id = $2`, host, id, f.Title, f.Description, f.Location, f.StartsAt, f.EndsAt, f.CoverID)
	return err
}

func (r Repo) Delete(ctx context.Context, id string) error {
	_, err := r.DB.Exec(ctx, `delete from events where id = $1`, id)
	return err
}

func (r Repo) SetRSVP(ctx context.Context, id, user, status string) error {
	_, err := r.DB.Exec(ctx, `insert into event_rsvps (event_id, user_id, status) values ($1, $2, $3)
		on conflict (event_id, user_id) do update set status = excluded.status`, id, user, status)
	return err
}

func (r Repo) ClearRSVP(ctx context.Context, id, user string) error {
	_, err := r.DB.Exec(ctx, `delete from event_rsvps where event_id = $1 and user_id = $2`, id, user)
	return err
}

func (r Repo) Attendees(ctx context.Context, viewer, id string) ([]events.Attendee, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (a events.Attendee, err error) {
		return a, row.Scan(append(pg.UserDest(&a.User), &a.Status)...)
	}, `select `+pg.UserCols("u")+`, r.status
		from event_rsvps r join users u on u.id = r.user_id join events e on e.id = r.event_id
		where r.event_id = $2 and `+canSee+` order by r.status, r.created_at`, viewer, id)
}
