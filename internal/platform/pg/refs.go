package pg

import (
	"context"
	"strings"

	"zencial/internal/core"
)

// Contains is an ILIKE pattern matching param ($2, …) anywhere, with its % and _ taken literally.
func Contains(param string) string {
	return `'%' || replace(replace(replace(` + param + `, '\', '\\'), '%', '\%'), '_', '\_') || '%'`
}

// UserCols selects the columns of a core.UserRef from users aliased a. Someone whose access is revoked for their
// name shows without it; the stand-in handle has a dash, so no account can ever have it.
func UserCols(a string) string {
	return strings.ReplaceAll(`a.id, case when a.access_revoked_at is null then a.handle else 'hidden-user' end,
		case when a.access_revoked_at is null then a.display_name else 'Skjult / Hidden' end, a.avatar_id, a.verified_at is not null, `, "a.", a+".") + Supporter(a)
}

// Supporter is true when user a (users aliased a) has a paid membership and shows it.
func Supporter(a string) string {
	return `(` + a + `.show_supporter and coalesce(` + a + `.supporter_until > now(), false))`
}

// UserDest is the scan target for UserCols.
func UserDest(u *core.UserRef) []any {
	return []any{&u.ID, &u.Handle, &u.DisplayName, &u.AvatarID, &u.Verified, &u.Supporter}
}

// IsAdmin is on DB so that a repository embedding it has the method its feature asks for.
func (d DB) IsAdmin(ctx context.Context, user string) (ok bool, err error) {
	err = d.QueryRow(ctx, `select is_admin from users where id = $1`, user).Scan(&ok)
	return
}

// NullUser scans UserCols from a left join, where the user may be missing.
type NullUser struct {
	id, handle, name, avatar *string
	verified, supporter      bool
}

func (n *NullUser) Dest() []any {
	return []any{&n.id, &n.handle, &n.name, &n.avatar, &n.verified, &n.supporter}
}

func (n NullUser) Ref() *core.UserRef {
	if n.id == nil {
		return nil
	}
	return &core.UserRef{ID: *n.id, Handle: *n.handle, DisplayName: *n.name, AvatarID: n.avatar, Verified: n.verified, Supporter: n.supporter}
}

// Media loads the media attached to owners through join table jt (post_media, listing_media), in order.
func Media(ctx context.Context, d DB, jt, fk string, owners []string) (map[string][]core.MediaRef, error) {
	type item struct {
		owner string
		m     core.MediaRef
	}
	items, err := List(ctx, d, func(r Row) (i item, err error) {
		return i, r.Scan(&i.owner, &i.m.ID, &i.m.Kind, &i.m.Status, &i.m.Width, &i.m.Height)
	}, `select j.`+fk+`, m.id, m.kind, m.status, m.width, m.height from `+jt+` j join media m on m.id = j.media_id
		where j.`+fk+` = any($1::uuid[]) order by j.position`, owners)
	if err != nil {
		return nil, err
	}
	out := map[string][]core.MediaRef{}
	for _, i := range items {
		out[i.owner] = append(out[i.owner], i.m)
	}
	return out, nil
}

// TakesRequests is true when owner's requests_from (users aliased o) lets viewer send them a friend request:
// 'everyone', or 'friends_of_friends' when the two share a friend.
func TakesRequests(o, viewer string) string {
	return `(` + o + `.requests_from = 'everyone' or (` + o + `.requests_from = 'friends_of_friends' and exists (
		select 1 from friendships a join friendships b on b.status = 'accepted'
			and (case when a.requester_id = ` + o + `.id then a.addressee_id else a.requester_id end) in (b.requester_id, b.addressee_id)
		where a.status = 'accepted' and ` + o + `.id in (a.requester_id, a.addressee_id) and ` + viewer + ` in (b.requester_id, b.addressee_id)
			and ` + viewer + ` <> ` + o + `.id)))`
}

// CanView is true when viewer may see what owner shared with audience: a column or literal holding
// 'everyone', 'friends' or 'only_me' (users.posts_visibility and the like).
func CanView(audience, owner, viewer string) string {
	return `(` + owner + ` = ` + viewer + ` or ` + audience + ` = 'everyone' or (` + audience + ` = 'friends' and ` + Friends(owner, viewer) + `))`
}

// Friends is true when users a and b (columns or params) are accepted friends.
func Friends(a, b string) string {
	return `exists (select 1 from friendships f where f.status = 'accepted'
		and ((f.requester_id = ` + a + ` and f.addressee_id = ` + b + `) or (f.requester_id = ` + b + ` and f.addressee_id = ` + a + `)))`
}

// EventGuest is true when viewer may see event e (an alias of events) as far as its own visibility goes:
// it's public, or viewer hosts it, is invited or has RSVP'd. Community access is checked separately.
func EventGuest(e, viewer string) string {
	return `(` + e + `.visibility = 'public' or ` + e + `.host_id = ` + viewer + `
		or exists (select 1 from event_invites i where i.event_id = ` + e + `.id and i.user_id = ` + viewer + `)
		or exists (select 1 from event_rsvps r where r.event_id = ` + e + `.id and r.user_id = ` + viewer + `))`
}
