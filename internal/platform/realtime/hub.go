// Package realtime pushes events to logged-in users over one WebSocket each tab.
package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"zencial/internal/platform/httpx"
)

// Hub tracks open sockets per user.
// shortcut: in-process only; with several API replicas, fan out through Postgres LISTEN/NOTIFY.
type Hub struct {
	Origins []string // allowed Origin hosts, e.g. "zencial.net", "localhost:5173"

	mu    sync.Mutex
	conns map[string]map[chan []byte]context.CancelFunc
}

// Send delivers an event to every open tab of a user. Slow tabs drop events.
func (h *Hub) Send(userID string, event any) {
	b, err := json.Marshal(event)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.conns[userID] {
		select {
		case ch <- b:
		default:
		}
	}
}

// Close ends every open socket of a user, for when their sessions end. Tabs still logged in reconnect.
func (h *Hub) Close(userID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, stop := range h.conns[userID] {
		stop()
	}
}

func (h *Hub) add(userID string, ch chan []byte, stop context.CancelFunc) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns == nil {
		h.conns = map[string]map[chan []byte]context.CancelFunc{}
	}
	if h.conns[userID] == nil {
		h.conns[userID] = map[chan []byte]context.CancelFunc{}
	}
	h.conns[userID][ch] = stop
}

func (h *Hub) remove(userID string, ch chan []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.conns[userID], ch)
	if len(h.conns[userID]) == 0 {
		delete(h.conns, userID)
	}
}

// ServeHTTP upgrades an authenticated request to a WebSocket that only receives.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	userID := httpx.UserID(r.Context())
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: h.Origins})
	if err != nil {
		return
	}
	defer c.CloseNow()
	ch := make(chan []byte, 32)
	ctx, stop := context.WithCancel(r.Context())
	defer stop()
	h.add(userID, ch, stop)
	defer h.remove(userID, ch)

	ctx = c.CloseRead(ctx) // we ignore client frames; ctx ends when the client leaves
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-ch:
			if err := write(ctx, c, b); err != nil {
				return
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := c.Ping(pctx)
			cancel()
			if err != nil {
				slog.Debug("ws ping failed", "err", err)
				return
			}
		}
	}
}

func write(ctx context.Context, c *websocket.Conn, b []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.Write(ctx, websocket.MessageText, b)
}

// Online reports whether the user has at least one open tab.
func (h *Hub) Online(userID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.conns[userID]) > 0
}

// Users lists everyone with at least one open tab.
func (h *Hub) Users() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, 0, len(h.conns))
	for id := range h.conns {
		out = append(out, id)
	}
	return out
}
