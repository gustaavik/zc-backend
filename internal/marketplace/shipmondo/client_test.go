package shipmondo

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"zencial/internal/marketplace"
)

func TestParseEvent(t *testing.T) {
	c := Client{WebhookKey: "secret"}
	event := func(method jwt.SigningMethod, key any, status string) []byte {
		s, err := jwt.NewWithClaims(method, jwt.MapClaims{"webhook": "x", "data": map[string]any{"shipment_id": 123456789, "current_status": status}}).SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(map[string]string{"data": s})
		return b
	}
	for status, moving := range map[string]bool{"INFORMED": false, "GENERAL": false, "EN_ROUTE": true, "AVAILABLE_FOR_DELIVERY": true, "DELIVERED": true} {
		ev, err := c.ParseEvent(event(jwt.SigningMethodHS256, []byte("secret"), status))
		if err != nil || ev.ShipmentID != 123456789 || ev.Moving != moving {
			t.Errorf("%s: %+v, %v", status, ev, err)
		}
	}
	for name, b := range map[string][]byte{
		"wrong key": event(jwt.SigningMethodHS256, []byte("other"), "DELIVERED"),
		"unsigned":  event(jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, "DELIVERED"),
		"not json":  []byte("x"),
	} {
		if _, err := c.ParseEvent(b); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestBookAndLabel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "u" || p != "k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /shipments":
			var in struct {
				Parties []party
				Parcels []struct{ Weight int }
			}
			json.NewDecoder(r.Body).Decode(&in)
			if len(in.Parties) != 2 || in.Parties[0].Type != "sender" || in.Parties[1].City != "Lund" || in.Parcels[0].Weight != 2000 {
				w.WriteHeader(http.StatusUnprocessableEntity)
				return
			}
			io.WriteString(w, `{"id": 5, "pkg_no": "T5"}`)
		case "GET /shipments/5/labels":
			io.WriteString(w, `[{"base64": "JVBERg==", "file_format": "pdf"}]`)
		}
	}))
	defer srv.Close()
	c := Client{URL: srv.URL, User: "u", Key: "k"}
	s, err := c.Book(context.Background(), marketplace.Parcel{Grams: 2000, To: marketplace.Address{City: "Lund"}})
	if err != nil || s.ID != 5 || s.TrackingNumber != "T5" {
		t.Fatalf("%+v, %v", s, err)
	}
	if pdf, err := c.Label(context.Background(), 5); err != nil || string(pdf) != "%PDF" {
		t.Fatalf("%q, %v", pdf, err)
	}
	c.Key = "wrong"
	if _, err := c.Book(context.Background(), marketplace.Parcel{}); err == nil {
		t.Fatal("refused booking reported as booked")
	}
}
