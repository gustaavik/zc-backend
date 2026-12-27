// Package postgres implements communities.Repository.
package postgres

import (
	"context"

	"zencial/internal/communities"
	"zencial/internal/core"
	"zencial/internal/platform/pg"
)

type Repo struct{ DB pg.DB }

var _ communities.Repository = Repo{}

func (r Repo) IsAdmin(ctx context.Context, user string) (bool, error) { return r.DB.IsAdmin(ctx, user) }

// invited is true when user $1 has an invite to community c from someone who moderates it now. A member's invite
// from when the community was public, or a former moderator's, doesn't skip approval.
const invited = `exists (select 1 from community_invites i join community_members b on b.community_id = i.community_id
	and b.user_id = i.invited_by and b.status = 'active' and b.role in ('owner', 'moderator')
	where i.community_id = c.id and i.user_id = $1)`

const cols = `c.id, c.slug, c.name, c.description, c.visibility, c.avatar_id, c.cover_id, c.created_at,
	(select count(*) from community_members m where m.community_id = c.id and m.status = 'active'),
	(select case when m.status = 'pending' then 'pending' else m.role end from community_members m
		where m.community_id = c.id and m.user_id = $1),
	exists (select 1 from users v where v.id = $1 and v.supporter_until > now()), ` + invited

func scan(r pg.Row) (c communities.Community, err error) {
	return c, r.Scan(&c.ID, &c.Slug, &c.Name, &c.Description, &c.Visibility, &c.AvatarID, &c.CoverID, &c.CreatedAt,
		&c.MemberCount, &c.MyRole, &c.ViewerSupports, &c.Invited)
}

func (r Repo) List(ctx context.Context, viewer string, q communities.ListQuery) ([]communities.Community, error) {
	where, order := `true`, `(select count(*) from community_members m where m.community_id = c.id) desc, c.id desc`
	if q.Mine {
		where = `exists (select 1 from community_members m where m.community_id = c.id and m.user_id = $1)`
		order = `c.name`
	}
	if q.Q != "" {
		where += ` and (c.search @@ (websearch_to_tsquery('danish', $3) || websearch_to_tsquery('english', $3)) or c.name ilike ` + pg.Contains("$3") + `)`
	}
	return pg.List(ctx, r.DB, scan, `select `+cols+` from communities c where `+where+
		` and ($3::text = $3::text) order by `+order+` limit $2`, viewer, q.Limit, q.Q)
}

const tsq = `(websearch_to_tsquery('danish', $2) || websearch_to_tsquery('english', $2))`

func (r Repo) Search(ctx context.Context, viewer, q string, limit int) ([]communities.Community, error) {
	return pg.List(ctx, r.DB, scan, `select `+cols+` from communities c
		where c.search @@ `+tsq+` or c.name ilike `+pg.Contains("$2")+`
		order by ts_rank(c.search, `+tsq+`) desc limit $3`, viewer, q, limit)
}

func (r Repo) Get(ctx context.Context, viewer, slug string) (communities.Community, error) {
	return scan(r.DB.QueryRow(ctx, `select `+cols+` from communities c where c.slug = $2`, viewer, slug))
}

func (r Repo) Create(ctx context.Context, owner, slug string, f communities.Fields) error {
	return r.DB.Tx(ctx, func(tx pg.DB) error {
		var id string
		if err := tx.QueryRow(ctx, `insert into communities (slug, name, description, visibility, owner_id)
			values ($1, $2, coalesce($3, ''), coalesce($4, 'public'), $5) returning id`,
			slug, f.Name, f.Description, f.Visibility, owner).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `insert into community_members (community_id, user_id, role) values ($1, $2, 'owner')`, id, owner)
		return err
	})
}

func (r Repo) Role(ctx context.Context, user, slug string) (id, role string, err error) {
	err = r.DB.QueryRow(ctx, `select c.id, coalesce((select m.role from community_members m
		where m.community_id = c.id and m.user_id = $1 and m.status = 'active'), '')
		from communities c where c.slug = $2`, user, slug).Scan(&id, &role)
	return
}

func (r Repo) Update(ctx context.Context, id, by string, f communities.Fields) error {
	// Avatar/cover must be the editor's own image. A community that opens up lets in those who were waiting.
	_, err := r.DB.Exec(ctx, `with c as (update communities set name = coalesce($2, name), description = coalesce($3, description),
		visibility = coalesce($4, visibility),
		avatar_id = case when $5::text is null then avatar_id when $5 = '' then null
			else (select m.id from media m where m.id = $5::uuid and m.owner_id = $6 and m.kind = 'image') end,
		cover_id = case when $7::text is null then cover_id when $7 = '' then null
			else (select m.id from media m where m.id = $7::uuid and m.owner_id = $6 and m.kind = 'image') end
		where id = $1 returning id, visibility)
		update community_members m set status = 'active' from c
		where m.community_id = c.id and c.visibility = 'public' and m.status = 'pending'`, id, f.Name, f.Description, f.Visibility, f.AvatarID, by, f.CoverID)
	return err
}

func (r Repo) Join(ctx context.Context, user, slug string) error {
	return r.DB.Tx(ctx, func(tx pg.DB) error {
		if _, err := tx.Exec(ctx, `insert into community_members (community_id, user_id, status)
			select c.id, $1, case when c.visibility = 'public' or c.slug = $3 or `+invited+` then 'active' else 'pending' end
			from communities c where c.slug = $2
			on conflict do nothing`, user, slug, core.SupporterCommunity); err != nil {
			return err
		}
		// Used up, so someone kicked later can't walk back in.
		_, err := tx.Exec(ctx, `delete from community_invites where user_id = $1
			and community_id = (select id from communities where slug = $2)`, user, slug)
		return err
	})
}

func (r Repo) Leave(ctx context.Context, id, user string) error {
	_, err := r.DB.Exec(ctx, `delete from community_members where community_id = $1 and user_id = $2`, id, user)
	return err
}

func (r Repo) Members(ctx context.Context, id, status string) ([]communities.Member, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (m communities.Member, err error) {
		return m, row.Scan(append(pg.UserDest(&m.User), &m.Role)...)
	}, `select `+pg.UserCols("u")+`, m.role
		from community_members m join users u on u.id = m.user_id where m.community_id = $1 and m.status = $2
		order by case m.role when 'owner' then 0 when 'moderator' then 1 else 2 end, u.display_name`, id, status)
}

func (r Repo) SetMember(ctx context.Context, id, user, role, byRole string) error {
	_, err := r.DB.Exec(ctx, `update community_members set status = 'active', role = $3
		where community_id = $1 and user_id = $2 and role <> 'owner' and (role = 'member' or $4 = 'owner')`, id, user, role, byRole)
	return err
}

func (r Repo) Kick(ctx context.Context, id, user, byRole string) error {
	_, err := r.DB.Exec(ctx, `delete from community_members where community_id = $1 and user_id = $2
		and role <> 'owner' and (role = 'member' or $3 = 'owner')`, id, user, byRole)
	return err
}

// candidate is true when u (users aliased u) is a friend of $2 with no membership of, or request to, community $1.
var candidate = pg.Friends("$2", "u.id") + ` and not exists (select 1 from community_members m where m.community_id = $1 and m.user_id = u.id)`

func (r Repo) Candidates(ctx context.Context, id, by string) ([]communities.Candidate, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (c communities.Candidate, err error) {
		return c, row.Scan(append(pg.UserDest(&c.User), &c.Invited)...)
	}, `select `+pg.UserCols("u")+`,
		exists (select 1 from community_invites i where i.community_id = $1 and i.user_id = u.id and i.invited_by = $2)
		from users u where `+candidate+` order by u.display_name`, id, by)
}

func (r Repo) Invite(ctx context.Context, id, by string, users []string) ([]string, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (u string, err error) { return u, row.Scan(&u) },
		`insert into community_invites (community_id, user_id, invited_by)
		select $1, u.id, $2 from users u where u.id = any($3::uuid[]) and `+candidate+`
		on conflict do nothing returning user_id`, id, by, users)
}

func (r Repo) Uninvite(ctx context.Context, id, by, user string) error {
	_, err := r.DB.Exec(ctx, `delete from community_invites where community_id = $1 and invited_by = $2 and user_id = $3`, id, by, user)
	return err
}
