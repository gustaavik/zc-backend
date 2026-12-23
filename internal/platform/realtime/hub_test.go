package realtime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"zencial/internal/platform/httpx"
)

// After a password reset the user's open sockets must end, or an intruder's tab keeps receiving.
func TestCloseEndsOpenSockets(t *testing.T) {
	h := &Hub{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(httpx.WithUser(r.Context(), "u")))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	for !h.Online("u") {
		time.Sleep(time.Millisecond)
	}
	h.Close("u")
	if _, _, err := c.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("socket still open: %v", err)
	}
}
