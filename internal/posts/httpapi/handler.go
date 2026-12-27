// Package httpapi serves posts over HTTP: decoding requests, calling the use cases, rendering JSON.
package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/time/rate"

	"zencial/internal/platform/httpx"
	"zencial/internal/posts"
)

type Handler struct{ Svc *posts.Service }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/feed", httpx.Handler(h.feed).ServeHTTP)
	r.Get("/posts", httpx.Handler(h.byTarget).ServeHTTP)
	// Posting, commenting and reacting notify others; limit them per user.
	writes := httpx.Limit(rate.Every(10*time.Second), 20, httpx.Me)
	r.With(writes).Post("/posts", httpx.Handler(h.create).ServeHTTP)
	r.Get("/posts/{id}", httpx.Handler(h.get).ServeHTTP)
	r.Patch("/posts/{id}", httpx.Handler(h.edit).ServeHTTP)
	r.Delete("/posts/{id}", httpx.Handler(h.delete).ServeHTTP)
	r.Get("/posts/{id}/comments", httpx.Handler(h.comments).ServeHTTP)
	r.With(writes).Post("/posts/{id}/comments", httpx.Handler(h.addComment).ServeHTTP)
	r.Delete("/comments/{id}", httpx.Handler(h.deleteComment).ServeHTTP)
	r.With(httpx.Limit(rate.Every(time.Second), 60, httpx.Me)).Put("/reactions/{type}/{id}", httpx.Handler(h.react).ServeHTTP)
	r.With(httpx.Limit(rate.Every(time.Second), 60, httpx.Me)).Put("/posts/{id}/vote", httpx.Handler(h.vote).ServeHTTP)
	r.Delete("/reactions/{type}/{id}", httpx.Handler(h.unreact).ServeHTTP)
}

func (h *Handler) feed(w http.ResponseWriter, r *http.Request) error {
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	ps, err := h.Svc.Feed(r.Context(), httpx.Me(r), posts.FeedQuery{Top: r.URL.Query().Get("tab") == "top", Offset: offset, Page: httpx.Page(r)})
	if err != nil {
		return err
	}
	return httpx.OK(w, Posts(ps))
}

func (h *Handler) byTarget(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	ps, err := h.Svc.ByTarget(r.Context(), httpx.Me(r), q.Get("target_type"), q.Get("target_id"), httpx.Page(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, Posts(ps))
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		TargetType   string         `json:"target_type"`
		TargetID     string         `json:"target_id"`
		Body         string         `json:"body"`
		MediaIDs     []string       `json:"media_ids"`
		SharedPostID *string        `json:"shared_post_id"`
		MusicID      *string        `json:"music_id"`
		MusicStart   int            `json:"music_start"`
		Poll         *posts.NewPoll `json:"poll"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	p, err := h.Svc.Create(r.Context(), posts.NewPost{AuthorID: httpx.Me(r), TargetType: in.TargetType, TargetID: in.TargetID,
		Body: in.Body, MediaIDs: in.MediaIDs, SharedPostID: in.SharedPostID, MusicID: in.MusicID, MusicStart: in.MusicStart, Poll: in.Poll})
	if err != nil {
		return err
	}
	return httpx.Created(w, PostOf(p))
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	p, err := h.Svc.Get(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	return httpx.OK(w, PostOf(p))
}

func (h *Handler) edit(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Body     string   `json:"body"`
		MediaIDs []string `json:"media_ids"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	p, err := h.Svc.Edit(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), in.Body, in.MediaIDs)
	if err != nil {
		return err
	}
	return httpx.OK(w, PostOf(p))
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Delete(r.Context(), httpx.Me(r), chi.URLParam(r, "id")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) vote(w http.ResponseWriter, r *http.Request) error {
	in := struct{ Choice int }{-1} // leaving it out must not vote for the first option
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	p, err := h.Svc.Vote(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), in.Choice)
	if err != nil {
		return err
	}
	return httpx.OK(w, PostOf(p))
}

func (h *Handler) comments(w http.ResponseWriter, r *http.Request) error {
	var after *string
	if a := r.URL.Query().Get("after"); a != "" {
		after = &a
	}
	cs, err := h.Svc.Comments(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), after)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(cs, commentOf))
}

func (h *Handler) addComment(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Body     string  `json:"body"`
		ParentID *string `json:"parent_id"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	c, err := h.Svc.AddComment(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), in.ParentID, in.Body)
	if err != nil {
		return err
	}
	return httpx.Created(w, commentOf(c))
}

func (h *Handler) deleteComment(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.DeleteComment(r.Context(), httpx.Me(r), chi.URLParam(r, "id")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) react(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Kind string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.React(r.Context(), httpx.Me(r), chi.URLParam(r, "type"), chi.URLParam(r, "id"), in.Kind); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) unreact(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Unreact(r.Context(), httpx.Me(r), chi.URLParam(r, "type"), chi.URLParam(r, "id")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// Post is the JSON for a post. Search renders posts with it too.
type Post struct {
	ID           string         `json:"id"`
	Body         string         `json:"body"`
	CreatedAt    time.Time      `json:"created_at"`
	EditedAt     *time.Time     `json:"edited_at"`
	TargetType   string         `json:"target_type"`
	TargetID     string         `json:"target_id"`
	Author       httpx.User     `json:"author"`
	Target       any            `json:"target"`
	Media        []httpx.Media  `json:"media"`
	Reactions    map[string]int `json:"reactions"`
	MyReaction   *string        `json:"my_reaction"`
	CommentCount int            `json:"comment_count"`
	ShareCount   int            `json:"share_count"`
	Shareable    bool           `json:"shareable"`
	Shared       *shared        `json:"shared"`
	Listing      *listing       `json:"listing"`
	Music        *music         `json:"music"`
	Poll         *poll          `json:"poll"`
}

type poll struct {
	Options  []string  `json:"options"`
	Votes    []int     `json:"votes"` // per option; null until the viewer has voted or it has ended
	Total    int       `json:"total"`
	MyChoice *int      `json:"my_choice"`
	EndsAt   time.Time `json:"ends_at"`
	Closed   bool      `json:"closed"`
}

type music struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Cover  string `json:"cover"`
	Start  int    `json:"start"`
}

type listing struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	PriceMinor int64   `json:"price_minor"`
	Currency   string  `json:"currency"`
	Status     string  `json:"status"`
	CoverID    *string `json:"cover_id"`
}

type shared struct {
	ID        string        `json:"id"`
	Body      string        `json:"body"`
	CreatedAt time.Time     `json:"created_at"`
	Author    httpx.User    `json:"author"`
	Media     []httpx.Media `json:"media"`
}

func PostOf(p posts.Post) Post {
	j := Post{ID: p.ID, Body: p.Body, CreatedAt: p.CreatedAt, EditedAt: p.EditedAt, TargetType: p.TargetType, TargetID: p.TargetID,
		Author: httpx.UserOf(p.Author), Media: httpx.MediaList(p.Media), Reactions: tally(p.Reactions), MyReaction: p.MyReaction,
		CommentCount: p.CommentCount, ShareCount: p.Shares, Shareable: p.Shareable}
	switch {
	case p.Community != nil:
		j.Target = map[string]string{"slug": p.Community.Slug, "name": p.Community.Name}
	case p.Event != nil:
		j.Target = map[string]string{"id": p.Event.ID, "title": p.Event.Title}
	case p.Wall != nil:
		j.Target = httpx.UserOf(*p.Wall)
	}
	if l := p.Listing; l != nil {
		j.Listing = &listing{l.ID, l.Title, l.PriceMinor, l.Currency, l.Status, l.CoverID}
	}
	if t := p.Music; t != nil {
		j.Music = &music{t.ID, t.Title, t.Artist, t.Cover, p.MusicStart}
	}
	if l := p.Poll; l != nil {
		j.Poll = &poll{Options: l.Options, MyChoice: l.MyChoice, EndsAt: l.EndsAt, Closed: l.Closed}
		for _, n := range l.Votes {
			j.Poll.Total += n
		}
		if l.ShowsResults() {
			j.Poll.Votes = l.Votes
		}
	}
	if s := p.Shared; s != nil {
		j.Shared = &shared{s.ID, s.Body, s.CreatedAt, httpx.UserOf(s.Author), httpx.MediaList(s.Media)}
	}
	return j
}

func Posts(ps []posts.Post) []Post { return httpx.Map(ps, PostOf) }

type comment struct {
	ID         string         `json:"id"`
	PostID     string         `json:"post_id"`
	ParentID   *string        `json:"parent_id"`
	Body       string         `json:"body"`
	CreatedAt  time.Time      `json:"created_at"`
	Author     httpx.User     `json:"author"`
	Reactions  map[string]int `json:"reactions"`
	MyReaction *string        `json:"my_reaction"`
}

func commentOf(c posts.Comment) comment {
	return comment{c.ID, c.PostID, c.ParentID, c.Body, c.CreatedAt, httpx.UserOf(c.Author), tally(c.Reactions), c.MyReaction}
}

// tally gives {} rather than null for things nobody reacted to.
func tally(m map[string]int) map[string]int {
	if m == nil {
		return map[string]int{}
	}
	return m
}
