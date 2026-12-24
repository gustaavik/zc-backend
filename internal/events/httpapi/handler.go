// Package httpapi serves events over HTTP.
package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/time/rate"

	"zencial/internal/events"
	"zencial/internal/platform/httpx"
)

type Handler struct{ Svc *events.Service }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/events", httpx.Handler(h.list).ServeHTTP)
	r.Post("/events", httpx.Handler(h.create).ServeHTTP)
	r.Get("/events/{id}", httpx.Handler(h.get).ServeHTTP)
	r.Patch("/events/{id}", httpx.Handler(h.update).ServeHTTP)
	r.Delete("/events/{id}", httpx.Handler(h.delete).ServeHTTP)
	r.Put("/events/{id}/rsvp", httpx.Handler(h.rsvp).ServeHTTP)
	r.Delete("/events/{id}/rsvp", httpx.Handler(h.unrsvp).ServeHTTP)
	r.Get("/events/{id}/attendees", httpx.Handler(h.attendees).ServeHTTP)
	r.Get("/events/{id}/invites", httpx.Handler(h.invites).ServeHTTP)
	r.With(httpx.Limit(rate.Every(30*time.Second), 10, httpx.Me)).Post("/events/{id}/invites", httpx.Handler(h.invite).ServeHTTP)
	r.Delete("/events/{id}/invites/{user}", httpx.Handler(h.uninvite).ServeHTTP)
}

func one(w http.ResponseWriter, e events.Event, err error) error {
	if err != nil {
		return err
	}
	return httpx.OK(w, eventOf(e))
}

// list: upcoming by default; ?community=<id>, ?mine=1 (hosting or RSVP'd), ?past=1, ?q=.
func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	es, err := h.Svc.List(r.Context(), httpx.Me(r), events.ListQuery{Past: q.Get("past") != "", Mine: q.Get("mine") != "",
		Community: q.Get("community"), Q: q.Get("q"), Limit: httpx.Page(r).Limit})
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(es, eventOf))
}

type input struct {
	Title       *string    `json:"title"`
	Description *string    `json:"description"`
	Location    *string    `json:"location"`
	StartsAt    *time.Time `json:"starts_at"`
	EndsAt      *time.Time `json:"ends_at"`
	CoverID     *string    `json:"cover_id"`
	CommunityID *string    `json:"community_id"`
	Visibility  *string    `json:"visibility"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) error {
	var in input
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	e, err := h.Svc.Create(r.Context(), httpx.Me(r), events.Fields(in))
	return one(w, e, err)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	e, err := h.Svc.Get(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
	return one(w, e, err)
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) error {
	var in input
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	e, err := h.Svc.Update(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), events.Fields(in))
	return one(w, e, err)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Delete(r.Context(), httpx.Me(r), chi.URLParam(r, "id")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) rsvp(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Status string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	e, err := h.Svc.RSVP(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), in.Status)
	return one(w, e, err)
}

func (h *Handler) unrsvp(w http.ResponseWriter, r *http.Request) error {
	e, err := h.Svc.Unrsvp(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
	return one(w, e, err)
}

func (h *Handler) attendees(w http.ResponseWriter, r *http.Request) error {
	as, err := h.Svc.Attendees(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	type attendee struct {
		User   httpx.User `json:"user"`
		Status string     `json:"status"`
	}
	return httpx.OK(w, httpx.Map(as, func(a events.Attendee) attendee { return attendee{httpx.UserOf(a.User), a.Status} }))
}

func (h *Handler) invites(w http.ResponseWriter, r *http.Request) error {
	us, err := h.Svc.Invites(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Users(us))
}

func (h *Handler) invite(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		UserIDs []string `json:"user_ids"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	us, err := h.Svc.Invite(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), in.UserIDs)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Users(us))
}

func (h *Handler) uninvite(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Uninvite(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), chi.URLParam(r, "user")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

type event struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Location    string            `json:"location"`
	StartsAt    time.Time         `json:"starts_at"`
	EndsAt      *time.Time        `json:"ends_at"`
	CoverID     *string           `json:"cover_id"`
	Host        httpx.User        `json:"host"`
	Community   map[string]string `json:"community"`
	Going       int               `json:"going"`
	Interested  int               `json:"interested"`
	MyRSVP      *string           `json:"my_rsvp"`
	Visibility  string            `json:"visibility"`
	CanInvite   bool              `json:"can_invite"`
}

func eventOf(e events.Event) event {
	j := event{ID: e.ID, Title: e.Title, Description: e.Description, Location: e.Location, StartsAt: e.StartsAt, EndsAt: e.EndsAt,
		CoverID: e.CoverID, Host: httpx.UserOf(e.Host), Going: e.Going, Interested: e.Interested, MyRSVP: e.MyRSVP,
		Visibility: e.Visibility, CanInvite: e.CanInvite}
	if e.Community != nil {
		j.Community = map[string]string{"slug": e.Community.Slug, "name": e.Community.Name}
	}
	return j
}
