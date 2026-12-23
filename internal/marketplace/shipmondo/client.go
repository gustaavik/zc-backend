// Package shipmondo implements marketplace.Carrier with Shipmondo, which books both GLS and PostNord.
package shipmondo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"zencial/internal/marketplace"
)

type Client struct {
	URL, User, Key string
	WebhookKey     string // the key the Shipment Monitor webhook was created with; must not be empty
}

var _ marketplace.Carrier = Client{}

var httpc = &http.Client{Timeout: 20 * time.Second} // booking waits for the carrier

func (c Client) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.User, c.Key)
	req.Header.Set("Content-Type", "application/json")
	res, err := httpc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("shipmondo %s %s: %s: %s", method, path, res.Status, msg)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}

type party struct {
	Type       string `json:"type"`
	Name       string `json:"name"`
	Address1   string `json:"address1"`
	Address2   string `json:"address2,omitempty"`
	PostalCode string `json:"postal_code"`
	City       string `json:"city"`
	Country    string `json:"country_code"`
	Email      string `json:"email"`
	Phone      string `json:"phone"`
}

func partyOf(kind string, a marketplace.Address, email string) party {
	return party{kind, a.Name, a.Line1, a.Line2, a.PostalCode, a.City, a.Country, email, a.Phone}
}

// Book sends the parcel to the parcel shop nearest the buyer.
// shortcut: Shipmondo has no idempotency key, so a timeout after it booked costs a second label; look the order up by reference if that shows on the bill.
func (c Client) Book(ctx context.Context, p marketplace.Parcel) (marketplace.Shipment, error) {
	var out struct {
		ID    int64  `json:"id"`
		PkgNo string `json:"pkg_no"`
	}
	err := c.call(ctx, http.MethodPost, "/shipments", map[string]any{
		"own_agreement": false, "product_code": p.Product, "service_codes": p.Services, "reference": p.OrderID,
		"automatic_select_service_point": true,
		"parties":                        []party{partyOf("sender", p.From, p.FromEmail), partyOf("receiver", p.To, p.ToEmail)},
		"parcels":                        []map[string]int{{"weight": p.Grams}},
	}, &out)
	if err == nil && out.ID == 0 {
		err = errors.New("shipmondo: booking has no id")
	}
	return marketplace.Shipment{ID: out.ID, TrackingNumber: out.PkgNo}, err
}

func (c Client) Label(ctx context.Context, id int64) ([]byte, error) {
	var out []struct {
		Base64 []byte `json:"base64"`
	}
	if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/shipments/%d/labels?label_format=a4_pdf", id), nil, &out); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("shipmondo: shipment %d has no label", id)
	}
	return out[0].Base64, nil
}

func (c Client) Cancel(ctx context.Context, id int64) error {
	return c.call(ctx, http.MethodPut, fmt.Sprintf("/shipments/%d/cancel", id), nil, nil)
}

type claims struct {
	Data struct {
		ShipmentID int64  `json:"shipment_id"`
		Status     string `json:"current_status"`
	} `json:"data"`
	jwt.RegisteredClaims
}

// ParseEvent reads a Shipment Monitor webhook: {"data": "<JWT signed with WebhookKey>"}.
func (c Client) ParseEvent(payload []byte) (marketplace.TrackingEvent, error) {
	var body struct{ Data string }
	if err := json.Unmarshal(payload, &body); err != nil {
		return marketplace.TrackingEvent{}, err
	}
	var cl claims
	if _, err := jwt.ParseWithClaims(body.Data, &cl, func(*jwt.Token) (any, error) { return []byte(c.WebhookKey), nil },
		jwt.WithValidMethods([]string{"HS256"})); err != nil {
		return marketplace.TrackingEvent{}, err
	}
	ev := marketplace.TrackingEvent{ShipmentID: cl.Data.ShipmentID}
	switch cl.Data.Status {
	case "EN_ROUTE", "AVAILABLE_FOR_DELIVERY", "DELIVERED":
		ev.Moving = true
	}
	return ev, nil
}
