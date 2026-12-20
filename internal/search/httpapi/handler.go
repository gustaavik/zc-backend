// Package httpapi serves GET /search?q=…[&type=…].
package httpapi

import (
	"net/http"
	"time"

	"zencial/internal/communities"
	"zencial/internal/events"
	"zencial/internal/marketplace"
	"zencial/internal/platform/httpx"
	posthttp "zencial/internal/posts/httpapi"
	"zencial/internal/search"
	"zencial/internal/users"
)

type Handler struct{ Svc *search.Service }

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	res, err := h.Svc.Search(r.Context(), httpx.Me(r), r.URL.Query().Get("q"), r.URL.Query().Get("type"))
	if err != nil {
		httpx.Fail(w, r, err)
		return
	}
	httpx.OK(w, results{
		People:      httpx.Map(res.People, func(m users.Match) httpx.User { return httpx.UserOf(m.User) }),
		Posts:       posthttp.Posts(res.Posts),
		Communities: httpx.Map(res.Communities, communityOf),
		Events:      httpx.Map(res.Events, eventOf),
		Listings:    httpx.Map(res.Listings, listingOf),
	})
}

// Search results are compact cards, lighter than each feature's full JSON.
type results struct {
	People      []httpx.User    `json:"people"`
	Posts       []posthttp.Post `json:"posts"`
	Communities []community     `json:"communities"`
	Events      []event         `json:"events"`
	Listings    []listing       `json:"listings"`
}

type community struct {
	ID          string  `json:"id"`
	Slug        string  `json:"slug"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Visibility  string  `json:"visibility"`
	AvatarID    *string `json:"avatar_id"`
	MemberCount int     `json:"member_count"`
}

func communityOf(c communities.Community) community {
	return community{c.ID, c.Slug, c.Name, c.Description, c.Visibility, c.AvatarID, c.MemberCount}
}

type event struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Location string    `json:"location"`
	StartsAt time.Time `json:"starts_at"`
	Going    int       `json:"going"`
}

func eventOf(e events.Event) event { return event{e.ID, e.Title, e.Location, e.StartsAt, e.Going} }

type listing struct {
	ID         string        `json:"id"`
	Title      string        `json:"title"`
	PriceMinor int64         `json:"price_minor"`
	Currency   string        `json:"currency"`
	Status     string        `json:"status"`
	Location   string        `json:"location"`
	Media      []httpx.Media `json:"media"`
}

func listingOf(l marketplace.Listing) listing {
	return listing{l.ID, l.Title, l.PriceMinor, l.Currency, l.Status, l.Location, httpx.MediaList(l.Media)}
}
