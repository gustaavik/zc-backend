// Package postgres implements events.Repository.
package postgres

import (
	"context"

	"zencial/internal/core"
	"zencial/internal/events"
	"zencial/internal/platform/pg"
)

type Repo struct{ pg.DB } // embedded for IsAdmin

var _ events.Repository = Repo{}

var selectEvent = `select e.id, e.title, e.description, e.location, e.starts_at, e.ends_at, e.cover_id, e.visibility, ` + pg.UserCols("u") + `,
	c.slug, c.name,
	(select count(*) from event_rsvps r where r.event_id = e.id and r.status = 'going'),
	(select count(*) from event_rsvps r where r.event_id = e.id and r.status = 'interested'),
	(select status from event_rsvps r where r.event_id = e.id and r.user_id = $1),
	e.host_id = $1 or (e.visibility = 'public' and (e.community_id is null or exists (select 1 from community_members m
		where m.community_id = e.community_id and m.user_id = $1 and m.status = 'active')))
	from events e join users u on u.id = e.host_id left join communities c on c.id = e.community_id`

func scan(r pg.Row) (e events.Event, err error) {
	var slug, name *string
	dest := append([]any{&e.ID, &e.Title, &e.Description, &e.Location, &e.StartsAt, &e.EndsAt, &e.CoverID, &e.Visibility}, pg.UserDest(&e.Host)...)
	if err = r.Scan(append(dest, &slug, &name, &e.Going, &e.Interested, &e.MyRSVP, &e.CanInvite)...); err == nil && slug != nil {
		e.Community = &events.CommunityRef{Slug: *slug, Name: *name}
	}
	return
}

// canSee hides events of private communities from non-members, and invite-only events from anyone
// not hosting, invited or RSVP'd, and any event across a block ($1 is the viewer).
var canSee = `(e.community_id is null or exists (select 1 from communities c where c.id = e.community_id and
	(c.visibility = 'public' or exists (select 1 from community_members m where m.community_id = c.id and m.user_id = $1 and m.status = 'active'))))
	and ` + pg.EventGuest("e", "$1") + ` and not ` + pg.Blocked("e.host_id", "$1")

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

func (r Repo) Create(ctx context.Context, host string, f events.Fields) (id string, err error) {
	err = r.DB.Tx(ctx, func(tx pg.DB) error {
		// The cover must be the host's own image.
		if err := tx.QueryRow(ctx, `insert into events (host_id, community_id, title, description, location, starts_at, ends_at, cover_id, visibility)
			values ($1, $2, $3, coalesce($4, ''), coalesce($5, ''), $6, $7,
				(select m.id from media m where m.id = $8::uuid and m.owner_id = $1 and m.kind = 'image'), coalesce($9, 'public'))
			returning id`, host, f.CommunityID, f.Title, f.Description, f.Location, f.StartsAt, f.EndsAt, f.CoverID, f.Visibility).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `insert into event_rsvps (event_id, user_id, status) values ($1, $2, 'going')`, id, host)
		return err
	})
	return
}

func (r Repo) Update(ctx context.Context, id, host string, f events.Fields) error {
	_, err := r.DB.Exec(ctx, `update events set title = coalesce($3, title), description = coalesce($4, description),
		location = coalesce($5, location), starts_at = coalesce($6, starts_at), ends_at = case when $6::timestamptz is null then coalesce($7, ends_at) else $7 end,
		cover_id = case when $8::text is null then cover_id when $8 = '' then null
			else (select m.id from media m where m.id = $8::uuid and m.owner_id = $1 and m.kind = 'image') end,
		visibility = coalesce($9, visibility)
		where id = $2`, host, id, f.Title, f.Description, f.Location, f.StartsAt, f.EndsAt, f.CoverID, f.Visibility)
	return err
}

// Invite adds those among users who may be invited (the community's active members for a community
// event, else by's friends); it returns those newly invited.
func (r Repo) Invite(ctx context.Context, id, by string, users []string) ([]string, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (u string, err error) { return u, row.Scan(&u) },
		`insert into event_invites (event_id, user_id, invited_by)
		select $1, u, $2 from unnest($3::uuid[]) u join events e on e.id = $1
		where u not in ($2, e.host_id) and not `+pg.Blocked("u", "$2")+` and not `+pg.Blocked("u", "e.host_id")+` and case when e.community_id is null
			then `+pg.Friends("$2", "u")+`
			else exists (select 1 from community_members cm where cm.community_id = e.community_id and cm.user_id = u and cm.status = 'active') end
		on conflict do nothing returning user_id`, id, by, users)
}

// Uninvite removes the invite and the user's RSVP, so they lose access to an invite-only event.
func (r Repo) Uninvite(ctx context.Context, id, user string) error {
	return r.DB.Tx(ctx, func(tx pg.DB) error {
		if _, err := tx.Exec(ctx, `delete from event_invites where event_id = $1 and user_id = $2`, id, user); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `delete from event_rsvps where event_id = $1 and user_id = $2`, id, user)
		return err
	})
}

func (r Repo) Invites(ctx context.Context, viewer, id string) ([]core.UserRef, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (u core.UserRef, err error) { return u, row.Scan(pg.UserDest(&u)...) },
		`select `+pg.UserCols("u")+` from event_invites i join users u on u.id = i.user_id join events e on e.id = i.event_id
		where i.event_id = $1 and $2 in (e.host_id, i.invited_by) order by i.created_at`, id, viewer)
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
		where r.event_id = $2 and not `+pg.Blocked("r.user_id", "$1")+` and `+canSee+` order by r.status, r.created_at`, viewer, id)
}
