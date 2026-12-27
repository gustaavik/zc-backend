// Package postgres implements posts.Repository.
package postgres

import (
	"context"
	"time"

	"zencial/internal/core"
	"zencial/internal/platform/pg"
	"zencial/internal/posts"
)

type Repo struct{ DB pg.DB }

var _ posts.Repository = Repo{}

// postCommunityOf is the community a post (alias p) lives in, directly or through its event.
func postCommunityOf(p string) string {
	return `(case ` + p + `.target_type when 'community' then ` + p + `.target_id
	when 'event' then (select e.community_id from events e where e.id = ` + p + `.target_id) end)`
}

// canSeeOf is true when viewer (a column or param) may read post p: not in a private community (or its events)
// they are not an active member of, for profile posts allowed by the author's posts_visibility,
// and for event posts not in an invite-only event they aren't a guest of. Posts whose community or
// event was deleted, or whose author and viewer have a block between them, are hidden: they'd otherwise pass the private-community check.
func canSeeOf(p, viewer string) string {
	return `not ` + pg.Blocked(p+".author_id", viewer) + ` and ` + readableOf(p, viewer)
}

// moderatesOf is true when viewer runs the community or event post p is in, as in CanModerate.
func moderatesOf(p, viewer string) string {
	return `(` + p + `.target_type = 'community' and exists (select 1 from community_members mo where mo.community_id = ` + p + `.target_id
		and mo.user_id = ` + viewer + ` and mo.status = 'active' and mo.role in ('owner', 'moderator'))
	or ` + p + `.target_type = 'event' and exists (select 1 from events mo where mo.id = ` + p + `.target_id and mo.host_id = ` + viewer + `))`
}

// readableOf is canSeeOf without the blocks.
func readableOf(p, viewer string) string {
	return `(` + p + `.target_type <> 'community' or exists (select 1 from communities c0 where c0.id = ` + p + `.target_id))
	and not exists (select 1 from communities c where c.id = ` + postCommunityOf(p) + ` and c.visibility = 'private'
	and not exists (select 1 from community_members cm where cm.community_id = c.id and cm.user_id = ` + viewer + ` and cm.status = 'active'))
	and (` + p + `.target_type <> 'profile' or exists (select 1 from users a where a.id = ` + p + `.author_id
		and ` + pg.CanView("a.posts_visibility", "a.id", viewer) + `))
	and (` + p + `.target_type <> 'event' or exists (select 1 from events ev where ev.id = ` + p + `.target_id
		and ` + pg.EventGuest("ev", viewer) + `))`
}

var (
	postCommunity = postCommunityOf("p")
	canSee        = canSeeOf("p", "$1")
	// canSeeHere also shows moderators the posts of someone they have a block with, in the place they run:
	// blocking a moderator must not put anyone out of their reach.
	canSeeHere = `(not ` + pg.Blocked("p.author_id", "$1") + ` or ` + moderatesOf("p", "$1") + `) and ` + readableOf("p", "$1")
	// restricted posts can't be shared: private-community posts, profile posts not meant for everyone
	// posts in invite-only events, and listing posts (a share couldn't show the listing).
	restricted = `(exists (select 1 from communities c where c.id = ` + postCommunity + ` and c.visibility = 'private')
	or (p.target_type = 'profile' and (select a.posts_visibility from users a where a.id = p.author_id) <> 'everyone')
	or (p.target_type = 'event' and (select ev.visibility from events ev where ev.id = p.target_id) = 'invite_only')
	or p.listing_id is not null)`
)

// friendIDs lists the viewer's ($1) accepted friends.
const friendIDs = `(select case when f.requester_id = $1 then f.addressee_id else f.requester_id end
	from friendships f where f.status = 'accepted' and $1 in (f.requester_id, f.addressee_id))`

// selectPost reads one row per post p for viewer $1; media and reaction counts are loaded after.
var selectPost = `select p.id, p.body, p.created_at, p.edited_at, p.target_type, p.target_id, ` + pg.UserCols("u") + `,
	tc.slug, tc.name, te.id, te.title, ` + pg.UserCols("tu") + `,
	(select kind from reactions r where r.subject_type = 'post' and r.subject_id = p.id and r.user_id = $1),
	(select count(*) from comments cc where cc.post_id = p.id),
	(select count(*) from posts s where s.shared_post_id = p.id and s.deleted_at is null),
	not ` + restricted + `,
	sp.id, sp.body, sp.created_at, ` + pg.UserCols("su") + `,
	pl.id, pl.title, pl.price_minor, pl.currency, pl.status,
	(select lm.media_id::text from listing_media lm where lm.listing_id = pl.id order by lm.position limit 1),
	p.music_id, p.music_title, p.music_artist, p.music_cover, p.music_start
	from posts p join users u on u.id = p.author_id
	left join communities tc on p.target_type = 'community' and tc.id = p.target_id
	left join events te on p.target_type = 'event' and te.id = p.target_id
	left join users tu on p.target_type = 'profile' and tu.id = p.target_id
	left join posts sp on sp.id = p.shared_post_id and sp.deleted_at is null and ` + canSeeOf("sp", "$1") + `
	left join users su on su.id = sp.author_id
	left join listings pl on pl.id = p.listing_id`

func scanPost(r pg.Row) (posts.Post, error) {
	var p posts.Post
	var cSlug, cName, eID, eTitle, spID, spBody *string
	var spAt *time.Time
	var lID, lTitle, lCurrency, lStatus, lCover *string
	var lPrice *int64
	var music struct{ id, title, artist, cover *string }
	var wall, sharedAuthor pg.NullUser
	dest := append([]any{&p.ID, &p.Body, &p.CreatedAt, &p.EditedAt, &p.TargetType, &p.TargetID}, pg.UserDest(&p.Author)...)
	dest = append(append(dest, &cSlug, &cName, &eID, &eTitle), wall.Dest()...)
	dest = append(dest, &p.MyReaction, &p.CommentCount, &p.Shares, &p.Shareable, &spID, &spBody, &spAt)
	dest = append(dest, sharedAuthor.Dest()...)
	if err := r.Scan(append(dest, &lID, &lTitle, &lPrice, &lCurrency, &lStatus, &lCover,
		&music.id, &music.title, &music.artist, &music.cover, &p.MusicStart)...); err != nil {
		return p, err
	}
	if cSlug != nil {
		p.Community = &posts.CommunityRef{Slug: *cSlug, Name: *cName}
	}
	if eID != nil {
		p.Event = &posts.EventRef{ID: *eID, Title: *eTitle}
	}
	p.Wall = wall.Ref()
	if music.id != nil {
		p.Music = &core.Track{ID: *music.id, Title: *music.title, Artist: *music.artist, Cover: *music.cover}
	}
	if lID != nil {
		p.Listing = &posts.ListingRef{ID: *lID, Title: *lTitle, PriceMinor: *lPrice, Currency: *lCurrency, Status: *lStatus, CoverID: lCover}
	}
	if spID != nil {
		p.Shared = &posts.SharedPost{ID: *spID, Body: *spBody, CreatedAt: *spAt, Author: *sharedAuthor.Ref()}
	}
	return p, nil
}

// list runs a selectPost query and fills in media, reaction counts and polls. args[0] is always the viewer.
func (r Repo) list(ctx context.Context, sql string, args ...any) ([]posts.Post, error) {
	ps, err := pg.List(ctx, r.DB, scanPost, sql, args...)
	if err != nil || len(ps) == 0 {
		return ps, err
	}
	ids, withShared := make([]string, len(ps)), make([]string, 0, 2*len(ps))
	for i, p := range ps {
		ids[i] = p.ID
		withShared = append(withShared, p.ID)
		if p.Shared != nil {
			withShared = append(withShared, p.Shared.ID)
		}
	}
	media, err := pg.Media(ctx, r.DB, "post_media", "post_id", withShared)
	if err != nil {
		return nil, err
	}
	n, err := counts(ctx, r.DB, "post", ids)
	if err != nil {
		return nil, err
	}
	polls, err := r.polls(ctx, args[0], ids)
	if err != nil {
		return nil, err
	}
	for i := range ps {
		ps[i].Media, ps[i].Reactions, ps[i].Poll = media[ps[i].ID], n[ps[i].ID], polls[ps[i].ID]
		if ps[i].Shared != nil {
			ps[i].Shared.Media = media[ps[i].Shared.ID]
		}
	}
	return ps, nil
}

func (r Repo) polls(ctx context.Context, viewer any, postIDs []string) (map[string]*posts.Poll, error) {
	out := map[string]*posts.Poll{}
	_, err := pg.List(ctx, r.DB, func(row pg.Row) (id string, err error) {
		var p posts.Poll
		err = row.Scan(&id, &p.Options, &p.EndsAt, &p.Closed, &p.MyChoice, &p.Votes)
		out[id] = &p
		return
	}, `select l.post_id, l.options, l.ends_at, l.ends_at <= now(),
		(select v.choice from poll_votes v where v.post_id = l.post_id and v.user_id = $1),
		array(select count(v.user_id) from generate_subscripts(l.options, 1) i
			left join poll_votes v on v.post_id = l.post_id and v.choice = i - 1 group by i order by i)
		from polls l where l.post_id = any($2::uuid[])`, viewer, postIDs)
	return out, err
}

// announcesPoll is true when user runs the community with the address slug and the post is in it.
func announcesPoll(user, ttype, tid, slug string) string {
	return `(` + ttype + ` = 'community' and exists (select 1 from community_members cm
		join communities c on c.id = cm.community_id where c.id = ` + tid + ` and c.slug = ` + slug + ` and cm.user_id = ` + user + `
		and cm.status = 'active' and cm.role in ('owner', 'moderator')))`
}

func (r Repo) AnnouncesPoll(ctx context.Context, user, ttype, tid string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select `+announcesPoll("$1", "$2", "$3", "$4"), user, ttype, tid, core.SupporterCommunity).Scan(&ok)
	return
}

func (r Repo) CommunityMembers(ctx context.Context, community string) ([]string, error) {
	return pg.Strings(ctx, r.DB, `select user_id from community_members where community_id = $1 and status = 'active'`, community)
}

// PollNotices reads who has been told from their notifications, so a restart neither repeats nor skips anyone.
// Results go out for a day after the end, if anyone voted, to those who can still see the post.
func (r Repo) PollNotices(ctx context.Context) ([]posts.PollNotice, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (x posts.PollNotice, err error) {
		return x, row.Scan(&x.Kind, &x.PostID, &x.AuthorID, &x.UserID)
	}, `select k.kind, p.id, p.author_id, t.user_id from polls l join posts p on p.id = l.post_id
		cross join lateral (select case when l.ends_at > now() then 'poll_ending' else 'poll_result' end,
			`+announcesPoll("p.author_id", "p.target_type", "p.target_id", "$1")+`) k(kind, announced)
		cross join lateral (
			select m.user_id from community_members m where k.announced and m.community_id = p.target_id and m.status = 'active'
				and case k.kind when 'poll_ending' then m.user_id <> p.author_id
					and not exists (select 1 from poll_votes v where v.post_id = p.id and v.user_id = m.user_id)
				else m.created_at < l.ends_at end
			union select v.user_id from poll_votes v where not k.announced and k.kind = 'poll_result' and v.post_id = p.id
			union select p.author_id where not k.announced and k.kind = 'poll_result') t(user_id)
		where l.ends_at between now() - interval '1 day' and now() + interval '1 day'
		and (k.kind = 'poll_ending' or exists (select 1 from poll_votes v where v.post_id = p.id))
		and `+canSeeOf("p", "t.user_id")+`
		and not exists (select 1 from notifications n where n.user_id = t.user_id and n.kind = k.kind and n.subject_id = p.id)`,
		core.SupporterCommunity)
}

func (r Repo) Vote(ctx context.Context, user, postID string, choice int) (bool, error) {
	n, err := r.DB.Exec(ctx, `insert into poll_votes (post_id, user_id, choice)
		select post_id, $2, $3 from polls where post_id = $1 and ends_at > now()
		on conflict (post_id, user_id) do update set choice = excluded.choice, created_at = now()`, postID, user, choice)
	return n > 0, err
}

// counts tallies reactions per kind for each subject.
func counts(ctx context.Context, db pg.DB, stype string, ids []string) (map[string]map[string]int, error) {
	type row struct {
		id, kind string
		n        int
	}
	rows, err := pg.List(ctx, db, func(r pg.Row) (x row, err error) { return x, r.Scan(&x.id, &x.kind, &x.n) },
		`select subject_id, kind, count(*) from reactions where subject_type = $1 and subject_id = any($2::uuid[]) group by 1, 2`, stype, ids)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]int{}
	for _, x := range rows {
		if out[x.id] == nil {
			out[x.id] = map[string]int{}
		}
		out[x.id][x.kind] = x.n
	}
	return out, nil
}

var feedWhere = ` where p.deleted_at is null and (p.author_id = $1 or p.author_id in ` + friendIDs + `
	or (p.target_type = 'community' and p.target_id in
		(select community_id from community_members where user_id = $1 and status = 'active')))
	and ` + canSee

// topScore weighs engagement against age (hours, gravity 1.5) and boosts friends.
const topScore = `((1 + (select count(*) from reactions r where r.subject_type = 'post' and r.subject_id = p.id)
	+ 2 * (select count(*) from comments c where c.post_id = p.id)
	+ 3 * (select count(*) from posts s where s.shared_post_id = p.id and s.deleted_at is null))
	* case when p.author_id in ` + friendIDs + ` then 1.5 else 1 end
	/ power(extract(epoch from now() - p.created_at) / 3600 + 2, 1.5))`

func (r Repo) Feed(ctx context.Context, viewer string, q posts.FeedQuery) ([]posts.Post, error) {
	if q.Top {
		// Score only the newest 500 posts the viewer can see, so the cost doesn't grow with the site.
		return r.list(ctx, selectPost+` where p.id in (select p.id from posts p`+feedWhere+` and p.created_at > now() - interval '7 days'
			order by p.id desc limit 500) order by `+topScore+` desc, p.id desc offset $2 limit $3`, viewer, q.Offset, q.Limit)
	}
	return r.list(ctx, selectPost+feedWhere+` and ($2::uuid is null or p.id < $2)
		order by p.id desc limit $3`, viewer, q.Before, q.Limit)
}

func (r Repo) ByTarget(ctx context.Context, viewer, ttype, tid string, p core.Page) ([]posts.Post, error) {
	return r.list(ctx, selectPost+` where p.deleted_at is null and p.target_type = $2 and p.target_id = $3
		and ($4::uuid is null or p.id < $4) and `+canSeeHere+` order by p.id desc limit $5`, viewer, ttype, tid, p.Before, p.Limit)
}

const tsq = `(websearch_to_tsquery('danish', $2) || websearch_to_tsquery('english', $2))`

func (r Repo) Search(ctx context.Context, viewer, q string, limit int) ([]posts.Post, error) {
	return r.list(ctx, selectPost+` where p.deleted_at is null and p.search @@ `+tsq+` and `+canSee+`
		order by ts_rank(p.search, `+tsq+`) desc, p.id desc limit $3`, viewer, q, limit)
}

func (r Repo) Get(ctx context.Context, viewer, id string) (posts.Post, error) {
	ps, err := r.list(ctx, selectPost+` where p.id = $2`, viewer, id)
	if err != nil {
		return posts.Post{}, err
	}
	if len(ps) == 0 {
		return posts.Post{}, core.ErrNotFound
	}
	return ps[0], nil
}

func (r Repo) Meta(ctx context.Context, viewer, id string) (m posts.Meta, err error) {
	err = r.DB.QueryRow(ctx, `select p.author_id, p.target_type, p.target_id, p.shared_post_id,
		p.deleted_at is null and `+canSeeHere+`,
		`+restricted+`
		from posts p where p.id = $2`, viewer, id).
		Scan(&m.AuthorID, &m.TargetType, &m.TargetID, &m.SharedPostID, &m.Visible, &m.Restricted)
	return
}

func (r Repo) CanPostTo(ctx context.Context, author, ttype, tid string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select case $2
		when 'profile' then $3::uuid = $1
		when 'community' then exists (select 1 from community_members where community_id = $3 and user_id = $1 and status = 'active')
		when 'event' then exists (select 1 from events e where e.id = $3 and (e.community_id is null or exists
			(select 1 from community_members cm where cm.community_id = e.community_id and cm.user_id = $1 and cm.status = 'active'))
			and `+pg.EventGuest("e", "$1")+`)
		else false end`, author, ttype, tid).Scan(&ok)
	return
}

func (r Repo) CanModerate(ctx context.Context, user, ttype, tid string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select (select is_admin from users where id = $1) or case $2
		when 'profile' then $3::uuid = $1
		when 'community' then exists (select 1 from community_members where community_id = $3 and user_id = $1
			and status = 'active' and role in ('owner', 'moderator'))
		when 'event' then exists (select 1 from events where id = $3 and host_id = $1)
		else false end`, user, ttype, tid).Scan(&ok)
	return
}

func (r Repo) OwnsMedia(ctx context.Context, user string, ids []string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select count(*) = cardinality($2::uuid[]) from media
		where id = any($2::uuid[]) and owner_id = $1 and status <> 'failed'`, user, ids).Scan(&ok)
	return
}

func (r Repo) Create(ctx context.Context, np posts.NewPost) (id string, err error) {
	err = r.DB.Tx(ctx, func(tx pg.DB) error {
		var mID, mTitle, mArtist, mCover *string
		if t := np.Music; t != nil {
			mID, mTitle, mArtist, mCover = &t.ID, &t.Title, &t.Artist, &t.Cover
		}
		if err := tx.QueryRow(ctx, `insert into posts (author_id, target_type, target_id, body, shared_post_id,
			music_id, music_title, music_artist, music_cover, music_start)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) returning id`, np.AuthorID, np.TargetType, np.TargetID, np.Body, np.SharedPostID,
			mID, mTitle, mArtist, mCover, np.MusicStart).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `insert into post_media (post_id, media_id, position)
			select $1, m, o from unnest($2::uuid[]) with ordinality as t(m, o)`, id, np.MediaIDs)
		if err != nil || np.Poll == nil {
			return err
		}
		_, err = tx.Exec(ctx, `insert into polls (post_id, options, ends_at) values ($1, $2, now() + make_interval(days => $3))`,
			id, np.Poll.Options, np.Poll.Days)
		return err
	})
	return
}

func (r Repo) Update(ctx context.Context, id, body string, mediaIDs []string) error {
	_, err := r.DB.Exec(ctx, `with m as (update post_media set position = t.o from unnest($3::uuid[]) with ordinality as t(m, o)
			where post_id = $1 and media_id = t.m)
		update posts set body = $2, edited_at = now() where id = $1`, id, body, mediaIDs)
	return err
}

// Delete also lets go of the post's media, so the hourly orphan cleanup removes the files, and of its poll and votes.
func (r Repo) Delete(ctx context.Context, id string) error {
	_, err := r.DB.Exec(ctx, `with m as (delete from post_media where post_id = $1), l as (delete from polls where post_id = $1)
		update posts set deleted_at = now() where id = $1`, id)
	return err
}

var selectComment = `select c.id, c.post_id, c.parent_id, c.body, c.created_at, ` + pg.UserCols("u") + `,
	(select kind from reactions r where r.subject_type = 'comment' and r.subject_id = c.id and r.user_id = $1)
	from comments c join users u on u.id = c.author_id`

func (r Repo) comments(ctx context.Context, sql string, args ...any) ([]posts.Comment, error) {
	cs, err := pg.List(ctx, r.DB, func(row pg.Row) (c posts.Comment, err error) {
		dest := append([]any{&c.ID, &c.PostID, &c.ParentID, &c.Body, &c.CreatedAt}, pg.UserDest(&c.Author)...)
		return c, row.Scan(append(dest, &c.MyReaction)...)
	}, sql, args...)
	if err != nil || len(cs) == 0 {
		return cs, err
	}
	ids := make([]string, len(cs))
	for i, c := range cs {
		ids[i] = c.ID
	}
	n, err := counts(ctx, r.DB, "comment", ids)
	for i := range cs {
		cs[i].Reactions = n[cs[i].ID]
	}
	return cs, err
}

func (r Repo) Comments(ctx context.Context, viewer, postID string, after *string, limit int) ([]posts.Comment, error) {
	return r.comments(ctx, selectComment+` where c.post_id = $2 and (not `+pg.Blocked("c.author_id", "$1")+`
			or exists (select 1 from posts p where p.id = c.post_id and `+moderatesOf("p", "$1")+`))
		and ($3::uuid is null or c.id > $3) order by c.id limit $4`, viewer, postID, after, limit)
}

func (r Repo) Comment(ctx context.Context, viewer, id string) (posts.Comment, error) {
	cs, err := r.comments(ctx, selectComment+` where c.id = $2`, viewer, id)
	if err != nil {
		return posts.Comment{}, err
	}
	if len(cs) == 0 {
		return posts.Comment{}, core.ErrNotFound
	}
	return cs[0], nil
}

func (r Repo) CreateComment(ctx context.Context, postID, author string, parentID *string, body string) (id string, err error) {
	err = r.DB.QueryRow(ctx, `insert into comments (post_id, author_id, parent_id, body) values ($1, $2, $3, $4) returning id`,
		postID, author, parentID, body).Scan(&id)
	return
}

func (r Repo) CommentMeta(ctx context.Context, id string) (m posts.CommentMeta, err error) {
	err = r.DB.QueryRow(ctx, `select post_id, author_id, parent_id from comments where id = $1`, id).
		Scan(&m.PostID, &m.AuthorID, &m.ParentID)
	return
}

func (r Repo) FriendsByHandle(ctx context.Context, user string, handles []string) ([]string, error) {
	return pg.Strings(ctx, r.DB, `select u.id from users u where u.handle = any($2::text[]::citext[]) and u.id in `+friendIDs, user, handles)
}

// DeleteComment removes the comment and its replies.
func (r Repo) DeleteComment(ctx context.Context, id string) error {
	_, err := r.DB.Exec(ctx, `delete from comments where id = $1`, id)
	return err
}

func (r Repo) SubjectOwner(ctx context.Context, stype, id string) (owner, postID string, err error) {
	q := `select author_id, id from posts where id = $1 and deleted_at is null`
	if stype == "comment" {
		q = `select author_id, post_id from comments where id = $1`
	}
	err = r.DB.QueryRow(ctx, q, id).Scan(&owner, &postID)
	return
}

func (r Repo) React(ctx context.Context, user, stype, id, kind string) error {
	_, err := r.DB.Exec(ctx, `insert into reactions (user_id, subject_type, subject_id, kind) values ($1, $2, $3, $4)
		on conflict (user_id, subject_type, subject_id) do update set kind = excluded.kind, created_at = now()`, user, stype, id, kind)
	return err
}

func (r Repo) Unreact(ctx context.Context, user, stype, id string) error {
	_, err := r.DB.Exec(ctx, `delete from reactions where user_id = $1 and subject_type = $2 and subject_id = $3`, user, stype, id)
	return err
}
