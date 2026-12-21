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

// UserCols selects the five columns of a core.UserRef from users aliased a.
func UserCols(a string) string {
	return strings.ReplaceAll(`a.id, a.handle, a.display_name, a.avatar_id, a.verified_at is not null`, "a.", a+".")
}

// UserDest is the scan target for UserCols.
func UserDest(u *core.UserRef) []any {
	return []any{&u.ID, &u.Handle, &u.DisplayName, &u.AvatarID, &u.Verified}
}

// NullUser scans UserCols from a left join, where the user may be missing.
type NullUser struct {
	id, handle, name, avatar *string
	verified                 bool
}

func (n *NullUser) Dest() []any { return []any{&n.id, &n.handle, &n.name, &n.avatar, &n.verified} }

func (n NullUser) Ref() *core.UserRef {
	if n.id == nil {
		return nil
	}
	return &core.UserRef{ID: *n.id, Handle: *n.handle, DisplayName: *n.name, AvatarID: n.avatar, Verified: n.verified}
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
