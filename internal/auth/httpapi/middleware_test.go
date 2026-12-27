package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"zencial/internal/auth"
	"zencial/internal/core"
	"zencial/internal/platform/httpx"
)

type sessions struct {
	auth.Repository
	err error
}

func (s sessions) SessionUser(context.Context, []byte) (string, error) { return "u", s.err }

// Clients log out on a 401, so a database problem must not look like one.
func TestDatabaseErrorIsNotALogout(t *testing.T) {
	for _, c := range []struct {
		err  error
		want int
	}{{nil, 200}, {core.ErrNotFound, 401}, {errors.New("db down"), 500}} {
		h := Middleware(&auth.Service{Repo: sessions{err: c.err}})(httpx.Require(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
		r, w := httptest.NewRequest("GET", "/", nil), httptest.NewRecorder()
		r.Header.Set("Authorization", "Bearer t")
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%v: got %d, want %d", c.err, w.Code, c.want)
		}
	}
}
