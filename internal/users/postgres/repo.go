// Package postgres implements users.Repository.
package postgres

import (
	"context"
	"strings"

	"zencial/internal/platform/pg"
	"zencial/internal/users"
)

type Repo struct{ DB pg.DB }

var _ users.Repository = Repo{}

func (r Repo) Account(ctx context.Context, id string) (a users.Account, err error) {
	err = r.DB.QueryRow(ctx, `select id, email, handle, display_name, bio, location, avatar_id, cover_id, locale,
		is_admin, verified_at is not null, password_hash is not null, email_verified_at is not null,
		array(select provider from oauth_identities o where o.user_id = users.id),
		(select count(*) from notifications n where n.user_id = users.id and n.read_at is null),
		(select count(*) from conversation_members cm join messages m on m.conversation_id = cm.conversation_id
			where cm.user_id = users.id and m.created_at > cm.last_read_at and m.sender_id <> users.id)
		from users where id = $1`, id).
		Scan(&a.ID, &a.Email, &a.Handle, &a.DisplayName, &a.Bio, &a.Location, &a.AvatarID, &a.CoverID, &a.Locale,
			&a.IsAdmin, &a.Verified, &a.HasPassword, &a.EmailVerified, &a.Providers, &a.UnreadNotifications, &a.UnreadMessages)
	return
}

// relation is the viewer's ($1) friendship with user u.
const relation = `case when u.id = $1 then 'self'
	when exists (select 1 from friendships f where f.status = 'accepted' and
		((f.requester_id = $1 and f.addressee_id = u.id) or (f.requester_id = u.id and f.addressee_id = $1))) then 'friends'
	when exists (select 1 from friendships f where f.requester_id = $1 and f.addressee_id = u.id) then 'outgoing'
	when exists (select 1 from friendships f where f.requester_id = u.id and f.addressee_id = $1) then 'incoming'
	else 'none' end`

func (r Repo) Profile(ctx context.Context, viewer, handle string) (p users.Profile, err error) {
	err = r.DB.QueryRow(ctx, `select u.id, u.handle, u.display_name, u.bio, u.location, u.avatar_id, u.cover_id,
		u.verified_at is not null, u.created_at, `+relation+`,
		(select count(*) from friendships f where f.status = 'accepted' and u.id in (f.requester_id, f.addressee_id))
		from users u where u.handle = $2`, viewer, handle).
		Scan(&p.ID, &p.Handle, &p.DisplayName, &p.Bio, &p.Location, &p.AvatarID, &p.CoverID, &p.Verified, &p.CreatedAt,
			&p.Friendship, &p.FriendCount)
	return
}

func (r Repo) Update(ctx context.Context, id string, c users.Changes) error {
	// Avatar/cover must be the user's own image; anything else clears it.
	_, err := r.DB.Exec(ctx, `update users set
		display_name = coalesce($2, display_name), bio = coalesce($3, bio), location = coalesce($4, location),
		avatar_id = case when $5::text is null then avatar_id when $5 = '' then null
			else (select m.id from media m where m.id = $5::uuid and m.owner_id = $1 and m.kind = 'image') end,
		cover_id = case when $6::text is null then cover_id when $6 = '' then null
			else (select m.id from media m where m.id = $6::uuid and m.owner_id = $1 and m.kind = 'image') end,
		locale = coalesce($7, locale)
		where id = $1`, id, c.DisplayName, c.Bio, c.Location, c.AvatarID, c.CoverID, c.Locale)
	return err
}

func (r Repo) Search(ctx context.Context, viewer, q string, limit int) ([]users.Match, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (m users.Match, err error) {
		return m, row.Scan(append(pg.UserDest(&m.User), &m.Friendship)...)
	}, `select `+pg.UserCols("u")+`, `+relation+`
		from users u where (u.handle::text || ' ' || u.display_name) ilike '%' || $2 || '%'
		order by similarity(u.handle::text || ' ' || u.display_name, $2) desc limit $3`, viewer, escapeLike(q), limit)
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
