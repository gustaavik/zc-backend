// Package communities handles groups: create, join, members and moderation roles.
package communities

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	"zencial/internal/httpx"
	"zencial/internal/views"
)

type Handler struct{ DB *pgxpool.Pool }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/communities", httpx.Handler(h.list).ServeHTTP)
	r.Post("/communities", httpx.Handler(h.create).ServeHTTP)
	r.Get("/communities/{slug}", httpx.Handler(h.get).ServeHTTP)
	r.Patch("/communities/{slug}", httpx.Handler(h.update).ServeHTTP)
	r.Post("/communities/{slug}/join", httpx.Handler(h.join).ServeHTTP)
	r.Post("/communities/{slug}/leave", httpx.Handler(h.leave).ServeHTTP)
	r.Get("/communities/{slug}/members", httpx.Handler(h.members).ServeHTTP)
	r.Put("/communities/{slug}/members/{user}", httpx.Handler(h.setMember).ServeHTTP)
	r.Delete("/communities/{slug}/members/{user}", httpx.Handler(h.kick).ServeHTTP)
}

const card = `json_build_object('id', c.id, 'slug', c.slug, 'name', c.name, 'description', c.description,
	'visibility', c.visibility, 'avatar_id', c.avatar_id, 'cover_id', c.cover_id, 'created_at', c.created_at,
	'member_count', (select count(*) from community_members m where m.community_id = c.id and m.status = 'active'),
	'my_role', (select case when m.status = 'pending' then 'pending' else m.role end from community_members m
		where m.community_id = c.id and m.user_id = $1))`

// list: ?mine=1 for joined ones, ?q= to search, otherwise biggest first.
func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	_, limit := httpx.Page(r)
	where, order := `true`, `(select count(*) from community_members m where m.community_id = c.id) desc, c.id desc`
	if q.Get("mine") != "" {
		where = `exists (select 1 from community_members m where m.community_id = c.id and m.user_id = $1)`
		order = `c.name`
	}
	if q.Get("q") != "" {
		where += ` and (c.search @@ (websearch_to_tsquery('danish', $3) || websearch_to_tsquery('english', $3)) or c.name ilike '%' || $3 || '%')`
	}
	b, err := views.JSON(r.Context(), h.DB, views.List(`select `+card+` from communities c where `+where+
		` and ($3::text = $3::text) order by `+order+` limit $2`), auth.UserID(r.Context()), limit, q.Get("q"))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

var slugRe = regexp.MustCompile(`^[a-z0-9-]{3,40}$`)

type input struct {
	Slug        string  `json:"slug"`
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Visibility  *string `json:"visibility"`
	AvatarID    *string `json:"avatar_id"`
	CoverID     *string `json:"cover_id"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) error {
	var in input
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	if !slugRe.MatchString(in.Slug) {
		return httpx.Invalid("slug_invalid")
	}
	if in.Name == nil || strings.TrimSpace(*in.Name) == "" {
		return httpx.Invalid("name_invalid")
	}
	me := auth.UserID(r.Context())
	err := pgx.BeginFunc(r.Context(), h.DB, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(r.Context(), `insert into communities (slug, name, description, visibility, owner_id)
			values ($1, $2, coalesce($3, ''), coalesce($4, 'public'), $5) returning id`,
			in.Slug, strings.TrimSpace(*in.Name), in.Description, in.Visibility, me).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `insert into community_members (community_id, user_id, role) values ($1, $2, 'owner')`, id, me)
		return err
	})
	if err != nil {
		return err
	}
	chi.RouteContext(r.Context()).URLParams.Add("slug", in.Slug)
	return h.get(w, r)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	b, err := views.JSON(r.Context(), h.DB, `select `+card+` from communities c where c.slug = $2`,
		auth.UserID(r.Context()), chi.URLParam(r, "slug"))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

// role returns the caller's active role in the community, or "".
func (h *Handler) role(r *http.Request) (id, role string, err error) {
	err = h.DB.QueryRow(r.Context(), `select c.id, coalesce((select m.role from community_members m
		where m.community_id = c.id and m.user_id = $1 and m.status = 'active'), '')
		from communities c where c.slug = $2`, auth.UserID(r.Context()), chi.URLParam(r, "slug")).Scan(&id, &role)
	return
}

func isMod(role string) bool { return role == "owner" || role == "moderator" }

func (h *Handler) update(w http.ResponseWriter, r *http.Request) error {
	id, role, err := h.role(r)
	if err != nil {
		return err
	}
	if !isMod(role) {
		return httpx.ErrForbidden
	}
	var in input
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	me := auth.UserID(r.Context())
	_, err = h.DB.Exec(r.Context(), `update communities set name = coalesce($2, name), description = coalesce($3, description),
		visibility = coalesce($4, visibility),
		avatar_id = case when $5::text is null then avatar_id when $5 = '' then null
			else (select m.id from media m where m.id = $5::uuid and m.owner_id = $6 and m.kind = 'image') end,
		cover_id = case when $7::text is null then cover_id when $7 = '' then null
			else (select m.id from media m where m.id = $7::uuid and m.owner_id = $6 and m.kind = 'image') end
		where id = $1`, id, in.Name, in.Description, in.Visibility, in.AvatarID, me, in.CoverID)
	if err != nil {
		return err
	}
	return h.get(w, r)
}

// join is instant for public communities and a request for private ones.
func (h *Handler) join(w http.ResponseWriter, r *http.Request) error {
	_, err := h.DB.Exec(r.Context(), `insert into community_members (community_id, user_id, status)
		select c.id, $1, case c.visibility when 'public' then 'active' else 'pending' end from communities c where c.slug = $2
		on conflict do nothing`, auth.UserID(r.Context()), chi.URLParam(r, "slug"))
	if err != nil {
		return err
	}
	return h.get(w, r)
}

func (h *Handler) leave(w http.ResponseWriter, r *http.Request) error {
	id, role, err := h.role(r)
	if err != nil {
		return err
	}
	if role == "owner" {
		return httpx.Invalid("owner_cannot_leave")
	}
	if _, err := h.DB.Exec(r.Context(), `delete from community_members where community_id = $1 and user_id = $2`, id, auth.UserID(r.Context())); err != nil {
		return err
	}
	return h.get(w, r)
}

// members lists active members; moderators also see pending requests (?status=pending).
func (h *Handler) members(w http.ResponseWriter, r *http.Request) error {
	id, role, err := h.role(r)
	if err != nil {
		return err
	}
	status := "active"
	if r.URL.Query().Get("status") == "pending" {
		if !isMod(role) {
			return httpx.ErrForbidden
		}
		status = "pending"
	}
	b, err := views.JSON(r.Context(), h.DB, views.List(`select json_build_object('user', `+views.User("u")+`, 'role', m.role)
		from community_members m join users u on u.id = m.user_id where m.community_id = $1 and m.status = $2
		order by case m.role when 'owner' then 0 when 'moderator' then 1 else 2 end, u.display_name`), id, status)
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

// setMember approves a pending member and/or sets their role. Only owners can make moderators.
func (h *Handler) setMember(w http.ResponseWriter, r *http.Request) error {
	id, role, err := h.role(r)
	if err != nil {
		return err
	}
	var in struct{ Role string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Role == "" {
		in.Role = "member"
	}
	if !isMod(role) || (in.Role != "member" && role != "owner") || in.Role == "owner" {
		return httpx.ErrForbidden
	}
	_, err = h.DB.Exec(r.Context(), `update community_members set status = 'active', role = $3
		where community_id = $1 and user_id = $2 and role <> 'owner'`, id, chi.URLParam(r, "user"), in.Role)
	if err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func (h *Handler) kick(w http.ResponseWriter, r *http.Request) error {
	id, role, err := h.role(r)
	if err != nil {
		return err
	}
	if !isMod(role) {
		return httpx.ErrForbidden
	}
	// Moderators can't remove the owner or other moderators.
	_, err = h.DB.Exec(r.Context(), `delete from community_members where community_id = $1 and user_id = $2
		and role <> 'owner' and (role = 'member' or $3 = 'owner')`, id, chi.URLParam(r, "user"), role)
	if err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}
