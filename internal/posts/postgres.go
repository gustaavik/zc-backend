package posts

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/views"
)

type PG struct{ DB *pgxpool.Pool }

// friendIDs lists the viewer's ($1) accepted friends.
const friendIDs = `(select case when f.requester_id = $1 then f.addressee_id else f.requester_id end
	from friendships f where f.status = 'accepted' and $1 in (f.requester_id, f.addressee_id))`

const feedWhere = ` where p.deleted_at is null and (p.author_id = $1 or p.author_id in ` + friendIDs + `
	or (p.target_type = 'community' and p.target_id in
		(select community_id from community_members where user_id = $1 and status = 'active')))
	and ` + views.CanSeePost

// topScore weighs engagement against age (hours, gravity 1.5) and boosts friends.
const topScore = `((1 + (select count(*) from reactions r where r.subject_type = 'post' and r.subject_id = p.id)
	+ 2 * (select count(*) from comments c where c.post_id = p.id)
	+ 3 * (select count(*) from posts s where s.shared_post_id = p.id and s.deleted_at is null))
	* case when p.author_id in ` + friendIDs + ` then 1.5 else 1 end
	/ power(extract(epoch from now() - p.created_at) / 3600 + 2, 1.5))`

func (p PG) Feed(ctx context.Context, viewer string, top bool, before *string, offset, limit int) ([]byte, error) {
	if top {
		return views.JSON(ctx, p.DB, views.List(views.Post+feedWhere+` and p.created_at > now() - interval '7 days'
			order by `+topScore+` desc, p.id desc offset $2 limit $3`), viewer, offset, limit)
	}
	return views.JSON(ctx, p.DB, views.List(views.Post+feedWhere+` and ($2::uuid is null or p.id < $2)
		order by p.id desc limit $3`), viewer, before, limit)
}

func (p PG) ByTarget(ctx context.Context, viewer, ttype, tid string, before *string, limit int) ([]byte, error) {
	return views.JSON(ctx, p.DB, views.List(views.Post+` where p.deleted_at is null and p.target_type = $2 and p.target_id = $3
		and ($4::uuid is null or p.id < $4) and `+views.CanSeePost+` order by p.id desc limit $5`), viewer, ttype, tid, before, limit)
}

func (p PG) Get(ctx context.Context, viewer, id string) ([]byte, error) {
	return views.JSON(ctx, p.DB, views.Post+` where p.id = $2`, viewer, id)
}

func (p PG) Meta(ctx context.Context, viewer, id string) (m Meta, err error) {
	err = p.DB.QueryRow(ctx, `select p.author_id, p.target_type, p.target_id, p.shared_post_id,
		p.deleted_at is null and `+views.CanSeePost+`,
		exists (select 1 from communities c where c.id = `+views.PostCommunity+` and c.visibility = 'private')
		from posts p where p.id = $2`, viewer, id).
		Scan(&m.AuthorID, &m.TargetType, &m.TargetID, &m.SharedPostID, &m.Visible, &m.InPrivateCommunity)
	return
}

func (p PG) CanPostTo(ctx context.Context, author, ttype, tid string) (ok bool, err error) {
	err = p.DB.QueryRow(ctx, `select case $2
		when 'profile' then $3::uuid = $1
		when 'community' then exists (select 1 from community_members where community_id = $3 and user_id = $1 and status = 'active')
		when 'event' then exists (select 1 from events e where e.id = $3 and (e.community_id is null or exists
			(select 1 from community_members cm where cm.community_id = e.community_id and cm.user_id = $1 and cm.status = 'active')))
		else false end`, author, ttype, tid).Scan(&ok)
	return
}

func (p PG) CanModerate(ctx context.Context, user, ttype, tid string) (ok bool, err error) {
	err = p.DB.QueryRow(ctx, `select (select is_admin from users where id = $1) or case $2
		when 'profile' then $3::uuid = $1
		when 'community' then exists (select 1 from community_members where community_id = $3 and user_id = $1
			and status = 'active' and role in ('owner', 'moderator'))
		when 'event' then exists (select 1 from events where id = $3 and host_id = $1)
		else false end`, user, ttype, tid).Scan(&ok)
	return
}

func (p PG) OwnsMedia(ctx context.Context, user string, ids []string) (ok bool, err error) {
	err = p.DB.QueryRow(ctx, `select count(*) = cardinality($2::uuid[]) from media
		where id = any($2::uuid[]) and owner_id = $1 and status <> 'failed'`, user, ids).Scan(&ok)
	return
}

func (p PG) Create(ctx context.Context, np NewPost) (id string, err error) {
	err = pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `insert into posts (author_id, target_type, target_id, body, shared_post_id)
			values ($1, $2, $3, $4, $5) returning id`, np.AuthorID, np.TargetType, np.TargetID, np.Body, np.SharedPostID).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `insert into post_media (post_id, media_id, position)
			select $1, m, o from unnest($2::uuid[]) with ordinality as t(m, o)`, id, np.MediaIDs)
		return err
	})
	return
}

func (p PG) UpdateBody(ctx context.Context, id, body string) error {
	_, err := p.DB.Exec(ctx, `update posts set body = $2, edited_at = now() where id = $1`, id, body)
	return err
}

func (p PG) Delete(ctx context.Context, id string) error {
	_, err := p.DB.Exec(ctx, `update posts set deleted_at = now() where id = $1`, id)
	return err
}

func (p PG) Comments(ctx context.Context, viewer, postID string, after *string, limit int) ([]byte, error) {
	return views.JSON(ctx, p.DB, views.List(views.Comment+` where c.post_id = $2 and c.deleted_at is null
		and ($3::uuid is null or c.id > $3) order by c.id limit $4`), viewer, postID, after, limit)
}

func (p PG) Comment(ctx context.Context, viewer, id string) ([]byte, error) {
	return views.JSON(ctx, p.DB, views.Comment+` where c.id = $2`, viewer, id)
}

func (p PG) CreateComment(ctx context.Context, postID, author string, parentID *string, body string) (id string, err error) {
	err = p.DB.QueryRow(ctx, `insert into comments (post_id, author_id, parent_id, body) values ($1, $2, $3, $4) returning id`,
		postID, author, parentID, body).Scan(&id)
	return
}

func (p PG) CommentMeta(ctx context.Context, id string) (postID, authorID string, parentID *string, err error) {
	err = p.DB.QueryRow(ctx, `select post_id, author_id, parent_id from comments where id = $1 and deleted_at is null`, id).
		Scan(&postID, &authorID, &parentID)
	return
}

// DeleteComment removes the comment and its replies.
func (p PG) DeleteComment(ctx context.Context, id string) error {
	_, err := p.DB.Exec(ctx, `delete from comments where id = $1`, id)
	return err
}

func (p PG) SubjectOwner(ctx context.Context, viewer, stype, id string) (owner, postID string, err error) {
	q := `select author_id, id from posts where id = $1 and deleted_at is null`
	if stype == "comment" {
		q = `select author_id, post_id from comments where id = $1 and deleted_at is null`
	}
	err = p.DB.QueryRow(ctx, q, id).Scan(&owner, &postID)
	return
}

func (p PG) React(ctx context.Context, user, stype, id, kind string) error {
	_, err := p.DB.Exec(ctx, `insert into reactions (user_id, subject_type, subject_id, kind) values ($1, $2, $3, $4)
		on conflict (user_id, subject_type, subject_id) do update set kind = excluded.kind, created_at = now()`, user, stype, id, kind)
	return err
}

func (p PG) Unreact(ctx context.Context, user, stype, id string) error {
	_, err := p.DB.Exec(ctx, `delete from reactions where user_id = $1 and subject_type = $2 and subject_id = $3`, user, stype, id)
	return err
}
