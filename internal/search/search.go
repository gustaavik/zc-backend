// Package search runs one query across people, posts, communities, events and listings.
package search

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	"zencial/internal/httpx"
	"zencial/internal/views"
)

type Handler struct{ DB *pgxpool.Pool }

const tsq = `(websearch_to_tsquery('danish', $2) || websearch_to_tsquery('english', $2))`

// ServeHTTP: GET /search?q=…[&type=people|posts|communities|events|listings]. Without type, 5 of each.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(q) < 2 || len(q) > 200 {
		httpx.JSON(w, 200, []byte(`{"people":[],"posts":[],"communities":[],"events":[],"listings":[]}`))
		return
	}
	limit := 5
	only := r.URL.Query().Get("type")
	if only != "" {
		limit = 30
	}
	part := func(name, sql string) string {
		if only != "" && only != name {
			return `'` + name + `', '[]'::json`
		}
		return `'` + name + `', (` + views.List(sql) + `)`
	}
	like := `'%' || replace(replace(replace($2, '\', '\\'), '%', '\%'), '_', '\_') || '%'`
	sql := `select json_build_object(` +
		part("people", `select `+views.User("u")+` from users u where (u.handle::text || ' ' || u.display_name) ilike `+like+`
			order by similarity(u.handle::text || ' ' || u.display_name, $2) desc limit $3`) + `, ` +
		part("posts", views.Post+` where p.deleted_at is null and p.search @@ `+tsq+` and `+views.CanSeePost+`
			order by ts_rank(p.search, `+tsq+`) desc, p.id desc limit $3`) + `, ` +
		part("communities", `select json_build_object('id', c.id, 'slug', c.slug, 'name', c.name, 'description', c.description,
			'visibility', c.visibility, 'avatar_id', c.avatar_id, 'member_count',
			(select count(*) from community_members m where m.community_id = c.id and m.status = 'active'))
			from communities c where c.search @@ `+tsq+` or c.name ilike `+like+` order by ts_rank(c.search, `+tsq+`) desc limit $3`) + `, ` +
		part("events", `select json_build_object('id', e.id, 'title', e.title, 'location', e.location, 'starts_at', e.starts_at,
			'going', (select count(*) from event_rsvps x where x.event_id = e.id and x.status = 'going'))
			from events e where e.search @@ `+tsq+` and (e.community_id is null or exists (select 1 from communities c
				where c.id = e.community_id and (c.visibility = 'public' or exists (select 1 from community_members m
				where m.community_id = c.id and m.user_id = $1 and m.status = 'active'))))
			order by e.starts_at desc limit $3`) + `, ` +
		part("listings", `select json_build_object('id', l.id, 'title', l.title, 'price_minor', l.price_minor, 'currency', l.currency,
			'status', l.status, 'location', l.location, 'media', `+views.MediaList("listing_media", "listing_id", "l.id")+`)
			from listings l where l.status <> 'sold' and (l.search @@ `+tsq+` or l.title ilike `+like+`) order by l.id desc limit $3`) + `)`
	b, err := views.JSON(r.Context(), h.DB, sql, auth.UserID(r.Context()), q, limit)
	if err != nil {
		httpx.Fail(w, r, err)
		return
	}
	httpx.JSON(w, 200, b)
}
