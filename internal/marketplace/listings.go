// Package marketplace handles listings (and, in payments.go, orders).
package marketplace

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	"zencial/internal/httpx"
	"zencial/internal/views"
)

type Handler struct {
	DB       *pgxpool.Pool
	Payments *Payments // nil when Stripe isn't configured
}

func (h *Handler) Routes(r chi.Router) {
	r.Get("/listings", httpx.Handler(h.list).ServeHTTP)
	r.Post("/listings", httpx.Handler(h.create).ServeHTTP)
	r.Get("/listings/{id}", httpx.Handler(h.get).ServeHTTP)
	r.Patch("/listings/{id}", httpx.Handler(h.update).ServeHTTP)
	r.Delete("/listings/{id}", httpx.Handler(h.delete).ServeHTTP)
	if h.Payments != nil {
		h.Payments.Routes(r)
	}
}

var Categories = []string{"electronics", "home", "clothing", "vehicles", "sports", "kids", "hobby", "books", "garden", "other"}

var card = `json_build_object('id', l.id, 'title', l.title, 'description', l.description, 'price_minor', l.price_minor,
	'currency', l.currency, 'category', l.category, 'condition', l.condition, 'location', l.location, 'status', l.status,
	'created_at', l.created_at, 'seller', ` + views.User("u") + `,
	'media', ` + views.MediaList("listing_media", "listing_id", "l.id") + `,
	'buyable', l.status = 'active' and u.stripe_payouts_enabled and l.price_minor > 0)
	from listings l join users u on u.id = l.seller_id`

// list filters: ?q, ?category, ?seller=<id>, ?min, ?max (minor units), ?before. Sold items only show for ?seller.
func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	before, limit := httpx.Page(r)
	minP, _ := strconv.ParseInt(q.Get("min"), 10, 64)
	maxP, _ := strconv.ParseInt(q.Get("max"), 10, 64)
	if maxP == 0 {
		maxP = 1 << 62
	}
	b, err := views.JSON(r.Context(), h.DB, views.List(`select `+card+` where
		($1::uuid is null or l.id < $1)
		and ($3 = '' or l.search @@ (websearch_to_tsquery('danish', $3) || websearch_to_tsquery('english', $3)) or l.title ilike '%' || $3 || '%')
		and ($4 = '' or l.category = $4)
		and (case when $5 = '' then l.status <> 'sold' else l.seller_id = nullif($5, '')::uuid end)
		and l.price_minor between $6 and $7
		order by l.id desc limit $2`), before, limit, q.Get("q"), q.Get("category"), q.Get("seller"), minP, maxP)
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

type input struct {
	Title       *string  `json:"title"`
	Description *string  `json:"description"`
	PriceMinor  *int64   `json:"price_minor"`
	Currency    *string  `json:"currency"`
	Category    *string  `json:"category"`
	Condition   *string  `json:"condition"`
	Location    *string  `json:"location"`
	Status      *string  `json:"status"`
	MediaIDs    []string `json:"media_ids"`
}

func validCategory(c *string) bool {
	if c == nil {
		return true
	}
	for _, k := range Categories {
		if k == *c {
			return true
		}
	}
	return false
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) error {
	var in input
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Title == nil || strings.TrimSpace(*in.Title) == "" || in.PriceMinor == nil || !validCategory(in.Category) || len(in.MediaIDs) > 10 {
		return httpx.Invalid("listing_invalid")
	}
	me := auth.UserID(r.Context())
	var id string
	err := pgx.BeginFunc(r.Context(), h.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `insert into listings (seller_id, title, description, price_minor, currency, category, condition, location)
			values ($1, $2, coalesce($3, ''), $4, coalesce($5, 'DKK'), coalesce($6, 'other'), coalesce($7, 'used'), coalesce($8, ''))
			returning id`, me, strings.TrimSpace(*in.Title), in.Description, in.PriceMinor, in.Currency, in.Category, in.Condition, in.Location).Scan(&id); err != nil {
			return err
		}
		return setMedia(r.Context(), tx, id, me, in.MediaIDs)
	})
	if err != nil {
		return err
	}
	chi.RouteContext(r.Context()).URLParams.Add("id", id)
	return h.get(w, r)
}

// setMedia replaces a listing's images with the seller's own images, in order.
func setMedia(ctx context.Context, tx pgx.Tx, listingID, owner string, ids []string) error {
	if _, err := tx.Exec(ctx, `delete from listing_media where listing_id = $1`, listingID); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `insert into listing_media (listing_id, media_id, position)
		select $1, t.m, t.o from unnest($2::uuid[]) with ordinality as t(m, o)
		join media on media.id = t.m and media.owner_id = $3 and media.kind = 'image'`, listingID, ids, owner)
	if err == nil && int(tag.RowsAffected()) != len(ids) {
		return httpx.Invalid("media_invalid")
	}
	return err
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	b, err := views.JSON(r.Context(), h.DB, `select `+card+` where l.id = $1`, chi.URLParam(r, "id"))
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
	if !validCategory(in.Category) || len(in.MediaIDs) > 10 {
		return httpx.Invalid("listing_invalid")
	}
	me, id := auth.UserID(r.Context()), chi.URLParam(r, "id")
	err := pgx.BeginFunc(r.Context(), h.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `update listings set title = coalesce($3, title), description = coalesce($4, description),
			price_minor = coalesce($5, price_minor), currency = coalesce($6, currency), category = coalesce($7, category),
			condition = coalesce($8, condition), location = coalesce($9, location), status = coalesce($10, status)
			where id = $1 and seller_id = $2`, id, me, in.Title, in.Description, in.PriceMinor, in.Currency, in.Category,
			in.Condition, in.Location, in.Status)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return httpx.ErrForbidden
		}
		if in.MediaIDs != nil {
			return setMedia(r.Context(), tx, id, me, in.MediaIDs)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return h.get(w, r)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) error {
	tag, err := h.DB.Exec(r.Context(), `delete from listings where id = $2 and
		(seller_id = $1 or (select is_admin from users where id = $1))
		and not exists (select 1 from orders o where o.listing_id = listings.id and o.status in ('pending', 'paid', 'shipped'))`, auth.UserID(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrForbidden
	}
	httpx.NoContent(w)
	return nil
}
