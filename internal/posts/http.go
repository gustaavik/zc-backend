package posts

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"zencial/internal/auth"
	"zencial/internal/httpx"
)

type Handler struct{ Svc *Service }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/feed", httpx.Handler(h.feed).ServeHTTP)
	r.Get("/posts", httpx.Handler(h.byTarget).ServeHTTP)
	r.Post("/posts", httpx.Handler(h.create).ServeHTTP)
	r.Get("/posts/{id}", httpx.Handler(h.get).ServeHTTP)
	r.Patch("/posts/{id}", httpx.Handler(h.edit).ServeHTTP)
	r.Delete("/posts/{id}", httpx.Handler(h.delete).ServeHTTP)
	r.Get("/posts/{id}/comments", httpx.Handler(h.comments).ServeHTTP)
	r.Post("/posts/{id}/comments", httpx.Handler(h.addComment).ServeHTTP)
	r.Delete("/comments/{id}", httpx.Handler(h.deleteComment).ServeHTTP)
	r.Put("/reactions/{type}/{id}", httpx.Handler(h.react).ServeHTTP)
	r.Delete("/reactions/{type}/{id}", httpx.Handler(h.unreact).ServeHTTP)
}

func me(r *http.Request) string { return auth.UserID(r.Context()) }

func send(w http.ResponseWriter, b []byte, err error) error {
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

func (h *Handler) feed(w http.ResponseWriter, r *http.Request) error {
	before, limit := httpx.Page(r)
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	b, err := h.Svc.Store.Feed(r.Context(), me(r), r.URL.Query().Get("tab") == "top", before, max(offset, 0), limit)
	return send(w, b, err)
}

func (h *Handler) byTarget(w http.ResponseWriter, r *http.Request) error {
	before, limit := httpx.Page(r)
	q := r.URL.Query()
	b, err := h.Svc.ByTarget(r.Context(), me(r), q.Get("target_type"), q.Get("target_id"), before, limit)
	return send(w, b, err)
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) error {
	var in NewPost
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	in.AuthorID = me(r)
	id, err := h.Svc.Create(r.Context(), in)
	if err != nil {
		return err
	}
	b, err := h.Svc.Store.Get(r.Context(), me(r), id)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, b)
	return nil
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	b, err := h.Svc.Get(r.Context(), me(r), chi.URLParam(r, "id"))
	return send(w, b, err)
}

func (h *Handler) edit(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Body string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.Edit(r.Context(), me(r), chi.URLParam(r, "id"), in.Body); err != nil {
		return err
	}
	return h.get(w, r)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Delete(r.Context(), me(r), chi.URLParam(r, "id")); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func (h *Handler) comments(w http.ResponseWriter, r *http.Request) error {
	var after *string
	if a := r.URL.Query().Get("after"); a != "" {
		after = &a
	}
	b, err := h.Svc.Comments(r.Context(), me(r), chi.URLParam(r, "id"), after, 50)
	return send(w, b, err)
}

func (h *Handler) addComment(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Body     string  `json:"body"`
		ParentID *string `json:"parent_id"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	b, err := h.Svc.AddComment(r.Context(), me(r), chi.URLParam(r, "id"), in.ParentID, in.Body)
	if err != nil {
		return err
	}
	httpx.JSON(w, http.StatusCreated, b)
	return nil
}

func (h *Handler) deleteComment(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.DeleteComment(r.Context(), me(r), chi.URLParam(r, "id")); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func (h *Handler) react(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Kind string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if err := h.Svc.React(r.Context(), me(r), chi.URLParam(r, "type"), chi.URLParam(r, "id"), in.Kind); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func (h *Handler) unreact(w http.ResponseWriter, r *http.Request) error {
	if err := h.Svc.Store.Unreact(r.Context(), me(r), chi.URLParam(r, "type"), chi.URLParam(r, "id")); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}
