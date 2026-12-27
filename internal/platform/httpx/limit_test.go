package httpx

import (
	"net/http/httptest"
	"testing"
)

// One home connection has a whole IPv6 /64, so its addresses must share a limit.
func TestClientIP(t *testing.T) {
	for addr, want := range map[string]string{
		"192.0.2.1":           "192.0.2.1",
		"192.0.2.1:5000":      "192.0.2.1",
		"::ffff:192.0.2.1":    "::ffff:192.0.2.1",
		"2001:db8:1:1::1":     "2001:db8:1:1::/64",
		"[2001:db8:1:1::2]:9": "2001:db8:1:1::/64",
		"2001:db8:1:2::1":     "2001:db8:1:2::/64",
		"[fe80::1%eth0]:9":    "fe80::/64",
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = addr
		if got := ClientIP(r); got != want {
			t.Errorf("%s: got %s, want %s", addr, got, want)
		}
	}
}
