package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	cases := []struct{ realIP, cf, want string }{
		{"162.158.1.2", "198.51.100.7", "198.51.100.7"}, // via Cloudflare: the visitor
		{"203.0.113.9", "198.51.100.7", "203.0.113.9"},  // direct hit faking the header: ignored
		{"2606:4700::1", "2001:db8::5", "2001:db8::5"},  // Cloudflare over IPv6
		{"162.158.1.2", "", "162.158.1.2"},              // no header
	}
	for _, c := range cases {
		var got string
		h := clientIP(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.RemoteAddr }))
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("X-Real-Ip", c.realIP)
		if c.cf != "" {
			r.Header.Set("CF-Connecting-IP", c.cf)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		if got != c.want {
			t.Errorf("X-Real-Ip %s, CF %q: got %s, want %s", c.realIP, c.cf, got, c.want)
		}
	}
}
