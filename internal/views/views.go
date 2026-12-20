// Package views holds SQL fragments that build API JSON in Postgres,
// so every endpoint returns posts, users and media in the same shape.
package views

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
)

// User renders a user row aliased as a.
func User(a string) string {
	return strings.ReplaceAll(`json_build_object('id', a.id, 'handle', a.handle, 'display_name', a.display_name,
		'avatar_id', a.avatar_id, 'verified', a.verified_at is not null)`, "a.", a+".")
}

// MediaList renders the media attached through join table jt (post_media / listing_media) on column fk = owner.
func MediaList(jt, fk, owner string) string {
	return `coalesce((select json_agg(json_build_object('id', m.id, 'kind', m.kind, 'status', m.status,
		'width', m.width, 'height', m.height) order by j.position)
		from ` + jt + ` j join media m on m.id = j.media_id where j.` + fk + ` = ` + owner + `), '[]'::json)`
}

// PostCommunity is the community a post p lives in, directly or through its event.
const PostCommunity = `(case p.target_type when 'community' then p.target_id
	when 'event' then (select e.community_id from events e where e.id = p.target_id) end)`

// CanSeePost is true when viewer ($1) may read post p: everything except posts in
// private communities (or their events) they are not an active member of.
const CanSeePost = `not exists (select 1 from communities c where c.id = ` + PostCommunity + ` and c.visibility = 'private'
	and not exists (select 1 from community_members cm where cm.community_id = c.id and cm.user_id = $1 and cm.status = 'active'))`

// Post selects one JSON object per post p (joined to author u) for viewer $1.
var Post = `select json_build_object(
	'id', p.id, 'body', p.body, 'created_at', p.created_at, 'edited_at', p.edited_at,
	'target_type', p.target_type, 'target_id', p.target_id,
	'author', ` + User("u") + `,
	'target', case p.target_type
		when 'community' then (select json_build_object('slug', c.slug, 'name', c.name) from communities c where c.id = p.target_id)
		when 'event' then (select json_build_object('id', e.id, 'title', e.title) from events e where e.id = p.target_id)
		when 'profile' then (select ` + User("tu") + ` from users tu where tu.id = p.target_id) end,
	'media', ` + MediaList("post_media", "post_id", "p.id") + `,
	'reactions', coalesce((select json_object_agg(kind, n) from (select kind, count(*) n from reactions r
		where r.subject_type = 'post' and r.subject_id = p.id group by kind) x), '{}'::json),
	'my_reaction', (select kind from reactions r where r.subject_type = 'post' and r.subject_id = p.id and r.user_id = $1),
	'comment_count', (select count(*) from comments cc where cc.post_id = p.id and cc.deleted_at is null),
	'share_count', (select count(*) from posts s where s.shared_post_id = p.id and s.deleted_at is null),
	'shareable', not exists (select 1 from communities c where c.id = ` + PostCommunity + ` and c.visibility = 'private'),
	'shared', (select json_build_object('id', sp.id, 'body', sp.body, 'created_at', sp.created_at,
			'author', ` + User("su") + `, 'media', ` + MediaList("post_media", "post_id", "sp.id") + `)
		from posts sp join users su on su.id = sp.author_id where sp.id = p.shared_post_id and sp.deleted_at is null)
) from posts p join users u on u.id = p.author_id`

// Comment selects one JSON object per comment c (joined to author u) for viewer $1.
var Comment = `select json_build_object(
	'id', c.id, 'post_id', c.post_id, 'parent_id', c.parent_id, 'body', c.body, 'created_at', c.created_at,
	'author', ` + User("u") + `,
	'reactions', coalesce((select json_object_agg(kind, n) from (select kind, count(*) n from reactions r
		where r.subject_type = 'comment' and r.subject_id = c.id group by kind) x), '{}'::json),
	'my_reaction', (select kind from reactions r where r.subject_type = 'comment' and r.subject_id = c.id and r.user_id = $1)
) from comments c join users u on u.id = c.author_id`

// List wraps a query of single JSON values into one JSON array.
func List(q string) string {
	return `select coalesce(json_agg(t.j), '[]'::json) from (` + q + `) t(j)`
}

type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// JSON runs a query returning one JSON value and hands back its raw bytes.
func JSON(ctx context.Context, db Querier, sql string, args ...any) ([]byte, error) {
	var b []byte
	err := db.QueryRow(ctx, sql, args...).Scan(&b)
	return b, err
}
