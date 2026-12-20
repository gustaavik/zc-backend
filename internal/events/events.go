// Package events handles events and RSVPs.
package events

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	"zencial/internal/httpx"
	"zencial/internal/views"
)

type Handler struct{ DB *pgxpool.Pool }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/events", httpx.Handler(h.list).ServeHTTP)
	r.Post("/events", httpx.Handler(h.create).ServeHTTP)
	r.Get("/events/{id}", httpx.Handler(h.get).ServeHTTP)
	r.Patch("/events/{id}", httpx.Handler(h.update).ServeHTTP)
	r.Delete("/events/{id}", httpx.Handler(h.delete).ServeHTTP)
	r.Put("/events/{id}/rsvp", httpx.Handler(h.rsvp).ServeHTTP)
	r.Delete("/events/{id}/rsvp", httpx.Handler(h.unrsvp).ServeHTTP)
	r.Get("/events/{id}/attendees", httpx.Handler(h.attendees).ServeHTTP)
}

var card = `json_build_object('id', e.id, 'title', e.title, 'description', e.description, 'location', e.location,
	'starts_at', e.starts_at, 'ends_at', e.ends_at, 'cover_id', e.cover_id, 'host', ` + views.User("u") + `,
	'community', (select json_build_object('slug', c.slug, 'name', c.name) from communities c where c.id = e.community_id),
	'going', (select count(*) from event_rsvps r where r.event_id = e.id and r.status = 'going'),
	'interested', (select count(*) from event_rsvps r where r.event_id = e.id and r.status = 'interested'),
	'my_rsvp', (select status from event_rsvps r where r.event_id = e.id and r.user_id = $1))
	from events e join users u on u.id = e.host_id`

// canSee hides events of private communities from non-members.
const canSee = `(e.community_id is null or exists (select 1 from communities c where c.id = e.community_id and
	(c.visibility = 'public' or exists (select 1 from community_members m where m.community_id = c.id and m.user_id = $1 and m.status = 'active'))))`

// list: upcoming by default; ?community=<id>, ?mine=1 (hosting or RSVP'd), ?past=1, ?q=.
func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	_, limit := httpx.Page(r)
	where, order := ` and coalesce(e.ends_at, e.starts_at) >= now()`, `e.starts_at`
	if q.Get("past") != "" {
		where, order = ` and coalesce(e.ends_at, e.starts_at) < now()`, `e.starts_at desc`
	}
	if q.Get("mine") != "" {
		where += ` and (e.host_id = $1 or exists (select 1 from event_rsvps r where r.event_id = e.id and r.user_id = $1))`
	}
	if q.Get("community") != "" {
		where += ` and e.community_id = $3::uuid`
	} else {
		where += ` and ($3::text = $3::text)`
	}
	if q.Get("q") != "" {
		where += ` and e.search @@ (websearch_to_tsquery('danish', $4) || websearch_to_tsquery('english', $4))`
	} else {
		where += ` and ($4::text = $4::text)`
	}
	b, err := views.JSON(r.Context(), h.DB, views.List(`select `+card+` where `+canSee+where+` order by `+order+` limit $2`),
		auth.UserID(r.Context()), limit, q.Get("community"), q.Get("q"))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

type input struct {
	Title       *string    `json:"title"`
	Description *string    `json:"description"`
	Location    *string    `json:"location"`
	StartsAt    *time.Time `json:"starts_at"`
	EndsAt      *time.Time `json:"ends_at"`
	CoverID     *string    `json:"cover_id"`
	CommunityID *string    `json:"community_id"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) error {
	var in input
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Title == nil || strings.TrimSpace(*in.Title) == "" || in.StartsAt == nil {
		return httpx.Invalid("event_invalid")
	}
	me := auth.UserID(r.Context())
	var id string
	// Community events need an active membership; cover must be the host's own image.
	err := h.DB.QueryRow(r.Context(), `insert into events (host_id, community_id, title, description, location, starts_at, ends_at, cover_id)
		select $1, $2, $3, coalesce($4, ''), coalesce($5, ''), $6, $7,
			(select m.id from media m where m.id = $8::uuid and m.owner_id = $1 and m.kind = 'image')
		where $2::uuid is null or exists (select 1 from community_members where community_id = $2 and user_id = $1 and status = 'active')
		returning id`, me, in.CommunityID, strings.TrimSpace(*in.Title), in.Description, in.Location, in.StartsAt, in.EndsAt, in.CoverID).Scan(&id)
	if err != nil {
		return err // no row → not a member → 404
	}
	if _, err := h.DB.Exec(r.Context(), `insert into event_rsvps (event_id, user_id, status) values ($1, $2, 'going')`, id, me); err != nil {
		return err
	}
	chi.RouteContext(r.Context()).URLParams.Add("id", id)
	return h.get(w, r)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	b, err := views.JSON(r.Context(), h.DB, `select `+card+` where e.id = $2 and `+canSee, auth.UserID(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) error {
	var in input
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	tag, err := h.DB.Exec(r.Context(), `update events set title = coalesce($3, title), description = coalesce($4, description),
		location = coalesce($5, location), starts_at = coalesce($6, starts_at), ends_at = coalesce($7, ends_at),
		cover_id = case when $8::text is null then cover_id when $8 = '' then null
			else (select m.id from media m where m.id = $8::uuid and m.owner_id = $1 and m.kind = 'image') end
		where id = $2 and host_id = $1`, auth.UserID(r.Context()), chi.URLParam(r, "id"),
		in.Title, in.Description, in.Location, in.StartsAt, in.EndsAt, in.CoverID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrForbidden
	}
	return h.get(w, r)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) error {
	tag, err := h.DB.Exec(r.Context(), `delete from events where id = $2 and
		(host_id = $1 or (select is_admin from users where id = $1))`, auth.UserID(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrForbidden
	}
	httpx.NoContent(w)
	return nil
}

func (h *Handler) rsvp(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Status string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	_, err := h.DB.Exec(r.Context(), `insert into event_rsvps (event_id, user_id, status)
		select e.id, $1, $3 from events e where e.id = $2 and `+canSee+`
		on conflict (event_id, user_id) do update set status = excluded.status`,
		auth.UserID(r.Context()), chi.URLParam(r, "id"), in.Status)
	if err != nil {
		return err
	}
	return h.get(w, r)
}

func (h *Handler) unrsvp(w http.ResponseWriter, r *http.Request) error {
	_, err := h.DB.Exec(r.Context(), `delete from event_rsvps where event_id = $2 and user_id = $1`, auth.UserID(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	return h.get(w, r)
}

func (h *Handler) attendees(w http.ResponseWriter, r *http.Request) error {
	b, err := views.JSON(r.Context(), h.DB, views.List(`select json_build_object('user', `+views.User("u")+`, 'status', r.status)
		from event_rsvps r join users u on u.id = r.user_id join events e on e.id = r.event_id
		where r.event_id = $2 and `+canSee+` order by r.status, r.created_at`), auth.UserID(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}
