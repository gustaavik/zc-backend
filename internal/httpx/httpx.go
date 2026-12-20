// Package httpx holds the small HTTP helpers every domain shares.
package httpx

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Error is a client-facing error. Code is an i18n key the frontend translates.
type Error struct {
	Status int
	Code   string
}

func (e *Error) Error() string { return e.Code }

var (
	ErrNotFound     = &Error{http.StatusNotFound, "not_found"}
	ErrForbidden    = &Error{http.StatusForbidden, "forbidden"}
	ErrUnauthorized = &Error{http.StatusUnauthorized, "unauthorized"}
)

func Invalid(code string) error  { return &Error{http.StatusBadRequest, code} }
func Conflict(code string) error { return &Error{http.StatusConflict, code} }

// Handler lets handlers return errors instead of writing them.
type Handler func(w http.ResponseWriter, r *http.Request) error

func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h(w, r); err != nil {
		Fail(w, r, err)
	}
}

func Fail(w http.ResponseWriter, r *http.Request, err error) {
	var e *Error
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &e):
	case errors.Is(err, pgx.ErrNoRows):
		e = ErrNotFound
	case errors.As(err, &pg) && pg.Code == "23505":
		e = &Error{http.StatusConflict, "taken"}
	case errors.As(err, &pg) && (pg.Code == "23514" || pg.Code == "23503" || pg.Code == "22P02" || pg.Code == "22001"):
		e = &Error{http.StatusBadRequest, "invalid"}
	default:
		slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		e = &Error{http.StatusInternalServerError, "server_error"}
	}
	JSON(w, e.Status, map[string]string{"error": e.Code})
}

func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if raw, ok := v.([]byte); ok { // pre-built JSON from Postgres
		w.Write(raw)
		return
	}
	json.NewEncoder(w).Encode(v)
}

func NoContent(w http.ResponseWriter) { w.WriteHeader(http.StatusNoContent) }

// Decode reads a JSON body of at most 1 MiB.
func Decode(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return Invalid("bad_json")
	}
	return nil
}

// Page reads ?before=<uuid> and ?limit=, capped at 50.
func Page(r *http.Request) (before *string, limit int) {
	if b := r.URL.Query().Get("before"); b != "" {
		before = &b
	}
	limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	return before, limit
}
