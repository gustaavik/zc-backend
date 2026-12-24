// Package httpapi serves communities over HTTP.
package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/time/rate"

	"zencial/internal/communities"
	"zencial/internal/platform/httpx"
)

type Handler struct{ Svc *communities.Service }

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
	r.Get("/communities/{slug}/invites", httpx.Handler(h.candidates).ServeHTTP)
	r.With(httpx.Limit(rate.Every(30*time.Second), 10, httpx.Me)).Post("/communities/{slug}/invites", httpx.Handler(h.invite).ServeHTTP)
	r.Delete("/communities/{slug}/invites/{user}", httpx.Handler(h.uninvite).ServeHTTP)
}

type input struct {
	Slug        string  `json:"slug"`
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Visibility  *string `json:"visibility"`
	AvatarID    *string `json:"avatar_id"`
	CoverID     *string `json:"cover_id"`
}

func (in input) fields() communities.Fields {
	return communities.Fields{Name: in.Name, Description: in.Description, Visibility: in.Visibility, AvatarID: in.AvatarID, CoverID: in.CoverID}
}

func one(w http.ResponseWriter, c communities.Community, err error) error {
	if err != nil {
		return err
	}
	return httpx.OK(w, CommunityOf(c))
}

// list: ?mine=1 for joined ones, ?q= to search, otherwise biggest first.
func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	cs, err := h.Svc.List(r.Context(), httpx.Me(r), communities.ListQuery{Mine: q.Get("mine") != "", Q: q.Get("q"), Limit: httpx.Page(r).Limit})
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(cs, CommunityOf))
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) error {
	var in input
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, err := h.Svc.Create(r.Context(), httpx.Me(r), in.Slug, in.fields())
	return one(w, c, err)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	c, err := h.Svc.Get(r.Context(), httpx.Me(r), chi.URLParam(r, "slug"))
	return one(w, c, err)
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) error {
	var in input
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, err := h.Svc.Update(r.Context(), httpx.Me(r), chi.URLParam(r, "slug"), in.fields())
	return one(w, c, err)
}

func (h *Handler) join(w http.ResponseWriter, r *http.Request) error {
	c, err := h.Svc.Join(r.Context(), httpx.Me(r), chi.URLParam(r, "slug"))
	return one(w, c, err)
}

func (h *Handler) leave(w http.ResponseWriter, r *http.Request) error {
	c, err := h.Svc.Leave(r.Context(), httpx.Me(r), chi.URLParam(r, "slug"))
	return one(w, c, err)
}

func (h *Handler) members(w http.ResponseWriter, r *http.Request) error {
	ms, err := h.Svc.Members(r.Context(), httpx.Me(r), chi.URLParam(r, "slug"), r.URL.Query().Get("status") == "pending")
	if err != nil {
		return err
	}
	type member struct {
		User httpx.User `json:"user"`
		Role string     `json:"role"`
	}
	return httpx.OK(w, httpx.Map(ms, func(m communities.Member) member { return member{httpx.UserOf(m.User), m.Role} }))
}

func (h *Handler) setMember(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Role string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.SetMember(r.Context(), httpx.Me(r), chi.URLParam(r, "slug"), chi.URLParam(r, "user"), in.Role); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) kick(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Kick(r.Context(), httpx.Me(r), chi.URLParam(r, "slug"), chi.URLParam(r, "user")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func candidatesOf(w http.ResponseWriter, cs []communities.Candidate, err error) error {
	if err != nil {
		return err
	}
	type candidate struct {
		User    httpx.User `json:"user"`
		Invited bool       `json:"invited"`
	}
	return httpx.OK(w, httpx.Map(cs, func(c communities.Candidate) candidate { return candidate{httpx.UserOf(c.User), c.Invited} }))
}

func (h *Handler) candidates(w http.ResponseWriter, r *http.Request) error {
	cs, err := h.Svc.Candidates(r.Context(), httpx.Me(r), chi.URLParam(r, "slug"))
	return candidatesOf(w, cs, err)
}

func (h *Handler) invite(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		UserIDs []string `json:"user_ids"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	cs, err := h.Svc.Invite(r.Context(), httpx.Me(r), chi.URLParam(r, "slug"), in.UserIDs)
	return candidatesOf(w, cs, err)
}

func (h *Handler) uninvite(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Uninvite(r.Context(), httpx.Me(r), chi.URLParam(r, "slug"), chi.URLParam(r, "user")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

type Community struct {
	ID             string    `json:"id"`
	Slug           string    `json:"slug"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	Visibility     string    `json:"visibility"`
	AvatarID       *string   `json:"avatar_id"`
	CoverID        *string   `json:"cover_id"`
	CreatedAt      time.Time `json:"created_at"`
	MemberCount    int       `json:"member_count"`
	MyRole         *string   `json:"my_role"`
	SupportersOnly bool      `json:"supporters_only"`
	CanJoin        bool      `json:"can_join"`
	Invited        bool      `json:"invited"`
	CanInvite      bool      `json:"can_invite"`
}

func CommunityOf(c communities.Community) Community {
	return Community{c.ID, c.Slug, c.Name, c.Description, c.Visibility, c.AvatarID, c.CoverID, c.CreatedAt, c.MemberCount, c.MyRole,
		c.SupportersOnly(), c.CanJoin(), c.Invited, c.CanInvite()}
}
