// Package httpapi serves profiles and account settings over HTTP.
package httpapi

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"zencial/internal/platform/httpx"
	"zencial/internal/users"
)

type Handler struct{ Svc *users.Service }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/me", httpx.Handler(h.me).ServeHTTP)
	r.Patch("/me", httpx.Handler(h.update).ServeHTTP)
	r.Get("/users", httpx.Handler(h.search).ServeHTTP)
	r.Get("/users/{handle}", httpx.Handler(h.profile).ServeHTTP)
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) error {
	a, err := h.Svc.Account(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, accountOf(a))
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		DisplayName *string `json:"display_name"`
		Bio         *string `json:"bio"`
		Location    *string `json:"location"`
		AvatarID    *string `json:"avatar_id"`
		CoverID     *string `json:"cover_id"`
		Locale      *string `json:"locale"`
		// privacy
		PostsVisibility    *string `json:"posts_visibility"`
		FriendsVisibility  *string `json:"friends_visibility"`
		LocationVisibility *string `json:"location_visibility"`
		RequestsFrom       *string `json:"requests_from"`
		ShowSupporter      *bool   `json:"show_supporter"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	a, err := h.Svc.Update(r.Context(), httpx.Me(r), users.Changes(in))
	if err != nil {
		return err
	}
	return httpx.OK(w, accountOf(a))
}

func (h *Handler) profile(w http.ResponseWriter, r *http.Request) error {
	p, err := h.Svc.Profile(r.Context(), httpx.Me(r), chi.URLParam(r, "handle"))
	if err != nil {
		return err
	}
	return httpx.OK(w, profile{p.ID, p.Handle, p.DisplayName, p.Bio, p.Location, p.AvatarID, p.CoverID, p.Verified, p.Supporter, p.CreatedAt,
		string(p.Friendship), p.FriendCount, p.CanSeePosts, p.CanSeeFriends, p.AcceptsRequests})
}

func (h *Handler) search(w http.ResponseWriter, r *http.Request) error {
	ms, err := h.Svc.Search(r.Context(), httpx.Me(r), r.URL.Query().Get("q"), httpx.Page(r).Limit)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(ms, func(m users.Match) match { return match{httpx.UserOf(m.User), string(m.Friendship)} }))
}

type account struct {
	ID                  string   `json:"id"`
	Email               string   `json:"email"`
	Handle              string   `json:"handle"`
	DisplayName         string   `json:"display_name"`
	Bio                 string   `json:"bio"`
	Location            string   `json:"location"`
	AvatarID            *string  `json:"avatar_id"`
	CoverID             *string  `json:"cover_id"`
	Locale              string   `json:"locale"`
	IsAdmin             bool     `json:"is_admin"`
	Verified            bool     `json:"verified"`
	HasPassword         bool     `json:"has_password"`
	EmailVerified       bool     `json:"email_verified"`
	Providers           []string `json:"providers"`
	UnreadNotifications int      `json:"unread_notifications"`
	UnreadMessages      int      `json:"unread_messages"`
	PostsVisibility     string   `json:"posts_visibility"`
	FriendsVisibility   string   `json:"friends_visibility"`
	LocationVisibility  string   `json:"location_visibility"`
	RequestsFrom        string   `json:"requests_from"`
	Supporter           bool     `json:"supporter"`
	ShowSupporter       bool     `json:"show_supporter"`
}

func accountOf(a users.Account) account {
	providers := a.Providers
	if providers == nil {
		providers = []string{}
	}
	return account{a.ID, a.Email, a.Handle, a.DisplayName, a.Bio, a.Location, a.AvatarID, a.CoverID, a.Locale,
		a.IsAdmin, a.Verified, a.HasPassword, a.EmailVerified, providers, a.UnreadNotifications, a.UnreadMessages,
		a.PostsVisibility, a.FriendsVisibility, a.LocationVisibility, a.RequestsFrom, a.Supporter, a.ShowSupporter}
}

type profile struct {
	ID              string    `json:"id"`
	Handle          string    `json:"handle"`
	DisplayName     string    `json:"display_name"`
	Bio             string    `json:"bio"`
	Location        string    `json:"location"`
	AvatarID        *string   `json:"avatar_id"`
	CoverID         *string   `json:"cover_id"`
	Verified        bool      `json:"verified"`
	Supporter       bool      `json:"supporter"`
	CreatedAt       time.Time `json:"created_at"`
	Friendship      string    `json:"friendship"`
	FriendCount     int       `json:"friend_count"`
	CanSeePosts     bool      `json:"can_see_posts"`
	CanSeeFriends   bool      `json:"can_see_friends"`
	AcceptsRequests bool      `json:"accepts_requests"`
}

type match struct {
	User       httpx.User `json:"user"`
	Friendship string     `json:"friendship"`
}
