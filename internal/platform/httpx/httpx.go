// Package httpx holds the HTTP plumbing every feature's handlers share:
// error responses, JSON in and out, paging and the logged-in user.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"zencial/internal/core"
)

var statusOf = map[core.Kind]int{
	core.KindInvalid:      http.StatusBadRequest,
	core.KindNotFound:     http.StatusNotFound,
	core.KindForbidden:    http.StatusForbidden,
	core.KindUnauthorized: http.StatusUnauthorized,
	core.KindConflict:     http.StatusConflict,
}

// Handler lets handlers return errors instead of writing them.
type Handler func(w http.ResponseWriter, r *http.Request) error

func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h(w, r); err != nil {
		Fail(w, r, err)
	}
}

// Fail writes {"error": code}. Errors that aren't core.Error are logged and hidden.
func Fail(w http.ResponseWriter, r *http.Request, err error) {
	var e *core.Error
	if !errors.As(err, &e) {
		slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		JSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	JSON(w, statusOf[e.Kind], map[string]string{"error": e.Code})
}

func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func OK(w http.ResponseWriter, v any) error {
	JSON(w, http.StatusOK, v)
	return nil
}

func Created(w http.ResponseWriter, v any) error {
	JSON(w, http.StatusCreated, v)
	return nil
}

func NoContent(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Decode reads a JSON body of at most 1 MiB.
func Decode(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return core.Invalid("bad_json")
	}
	return nil
}

// Page reads ?before=<uuid> and ?limit=, capped at 50.
func Page(r *http.Request) core.Page {
	p := core.Page{}
	if b := r.URL.Query().Get("before"); b != "" {
		p.Before = &b
	}
	p.Limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	if p.Limit <= 0 || p.Limit > 50 {
		p.Limit = 20
	}
	return p
}

type ctxKey struct{}

// UserID is the logged-in user's id, or "" for anonymous requests.
func UserID(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}

func Me(r *http.Request) string { return UserID(r.Context()) }

func WithUser(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// Require rejects anonymous requests.
func Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if Me(r) == "" {
			Fail(w, r, core.ErrUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
