package oidc

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A provider that is down when the API starts must work again without a restart.
func TestProviderRecovers(t *testing.T) {
	up := false
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q}`,
			srv.URL, srv.URL+"/auth", srv.URL+"/token", srv.URL+"/keys")
	}))
	defer srv.Close()
	ps := New("https://z.dk", []Config{{Name: "google", Issuer: srv.URL, ClientID: "id"}, {Name: "apple"}})
	if len(ps) != 1 {
		t.Fatalf("%d providers, want only the one with a client id", len(ps))
	}
	if _, err := ps["google"].AuthURL(context.Background(), "s", "v", "n"); err == nil {
		t.Fatal("no error while the provider is down")
	}
	up = true
	u, err := ps["google"].AuthURL(context.Background(), "s", "v", "n")
	if err != nil || !strings.HasPrefix(u, srv.URL+"/auth?") || !strings.Contains(u, "google%2Fcallback") {
		t.Fatalf("%s, %v", u, err)
	}
}
