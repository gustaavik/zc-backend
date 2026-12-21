package httpx

import (
	"maps"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Limit is a token bucket per key, such as ClientIP or Me.
// shortcut: in-memory and per-process; move to Redis/Postgres if the API runs as several replicas.
func Limit(every rate.Limit, burst int, key func(*http.Request) string) func(http.Handler) http.Handler {
	var mu sync.Mutex
	buckets := map[string]*rate.Limiter{}
	go func() {
		for range time.Tick(10 * time.Minute) {
			mu.Lock()
			// Forget only limiters that have refilled; clearing all would hand every attacker a fresh budget.
			maps.DeleteFunc(buckets, func(_ string, l *rate.Limiter) bool { return l.Tokens() >= float64(burst) })
			mu.Unlock()
		}
	}()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			k := key(r)
			mu.Lock()
			l, ok := buckets[k]
			if !ok {
				l = rate.NewLimiter(every, burst)
				buckets[k] = l
			}
			mu.Unlock()
			if !l.Allow() {
				JSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate_limited"})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ClientIP is the request's client address without the port (see clientIP in cmd/api for how it is set).
func ClientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host // without a proxy RemoteAddr carries the port, which changes per connection
	}
	return r.RemoteAddr
}
