package marketplace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"zencial/internal/core"
)

// Address is where a parcel goes to or comes from. Country is DK, SE or NO: online ordering only works there.
type Address struct {
	Name, Line1, Line2, PostalCode, City, Country, Phone string
}

var (
	postalCodes = map[string]*regexp.Regexp{
		"DK": regexp.MustCompile(`^\d{4}$`), "NO": regexp.MustCompile(`^\d{4}$`), "SE": regexp.MustCompile(`^\d{5}$`),
	}
	phone = regexp.MustCompile(`^\+?\d{8,15}$`)
)

// clean normalises a typed address and checks that parcels can be sent there.
func (a Address) clean() (Address, error) {
	for _, f := range []*string{&a.Name, &a.Line1, &a.Line2, &a.City} {
		*f = strings.TrimSpace(*f)
		if utf8.RuneCountInString(*f) > 100 {
			return a, core.Invalid("address_invalid")
		}
	}
	a.PostalCode = strings.ReplaceAll(a.PostalCode, " ", "")
	a.Phone = strings.NewReplacer(" ", "", "-", "").Replace(a.Phone)
	postal, ok := postalCodes[a.Country]
	// Greenland uses Danish postal codes (39xx) but is outside the EU's customs area.
	if !ok || a.Country == "DK" && strings.HasPrefix(a.PostalCode, "39") {
		return a, core.Invalid("country_unsupported")
	}
	if a.Name == "" || a.Line1 == "" || a.City == "" || !postal.MatchString(a.PostalCode) || !phone.MatchString(a.Phone) {
		return a, core.Invalid("address_invalid")
	}
	return a, nil
}

// parcelSizes in the order Rate lists its prices, with the heaviest parcel each allows.
var (
	parcelSizes = []string{"s", "m", "l"}
	MaxGrams    = map[string]int{"s": 2000, "m": 10000, "l": 20000}
)

func validParcelSize(s *string) bool { return s == nil || *s == "" || slices.Contains(parcelSizes, *s) }

// Rate is what the buyer pays for one carrier on one route. A route without a rate can't be ordered on.
type Rate struct {
	From, To, Carrier string // Carrier is gls or postnord
	Product, Services string // the carrier's codes at Shipmondo
	DKK, EUR          []int64
}

type Rates []Rate

// ParseRates reads the SHIPPING_RATES setting: a JSON list of rates, prices in minor units per parcel size (s, m, l).
func ParseRates(s string) (Rates, error) {
	var rs Rates
	if err := json.Unmarshal([]byte(s), &rs); err != nil {
		return nil, fmt.Errorf("shipping rates: %w", err)
	}
	for _, r := range rs {
		// Norway is outside the EU: parcels across its border need customs papers we don't make.
		known := postalCodes[r.From] != nil && postalCodes[r.To] != nil && (r.From == r.To || r.From != "NO" && r.To != "NO")
		if !known || r.Carrier != "gls" && r.Carrier != "postnord" || r.Product == "" {
			return nil, fmt.Errorf("shipping rates: bad route %s-%s %s", r.From, r.To, r.Carrier)
		}
		for _, prices := range [][]int64{r.DKK, r.EUR} {
			if len(prices) != len(parcelSizes) || slices.Min(prices) <= 0 {
				return nil, fmt.Errorf("shipping rates: %s-%s %s needs %d prices above 0 in dkk and eur", r.From, r.To, r.Carrier, len(parcelSizes))
			}
		}
	}
	return rs, nil
}

type ShippingOption struct {
	Carrier    string
	PriceMinor int64
	Rate       Rate
}

// Options lists the carriers that take a parcel of this size on the route.
func (rs Rates) Options(from, to, size, currency string) []ShippingOption {
	out := []ShippingOption{}
	i := slices.Index(parcelSizes, size)
	for _, r := range rs {
		if i < 0 || r.From != from || r.To != to {
			continue
		}
		price := r.DKK[i]
		if currency == "EUR" {
			price = r.EUR[i]
		}
		out = append(out, ShippingOption{r.Carrier, price, r})
	}
	return out
}

// Shipping is how an order is sent. ShipmentID is 0 until the seller gets the label.
type Shipping struct {
	Carrier, Product, Services, ParcelSize, TrackingNumber string
	ShipmentID                                             int64
	BookedAt                                               *time.Time
}

// TrackingURL is the carrier's own tracking page, or "" before the label is booked.
func (s Shipping) TrackingURL() string {
	if s.TrackingNumber == "" {
		return ""
	}
	n := url.QueryEscape(s.TrackingNumber)
	if s.Carrier == "gls" {
		return "https://gls-group.eu/DK/da/find-pakke?match=" + n
	}
	return "https://tracking.postnord.com/en/?id=" + n
}

// Parcel is everything the carrier needs to make a label.
type Parcel struct {
	OrderID, Product, Services string
	Grams                      int
	From, To                   Address
	FromEmail, ToEmail         string
}

type Shipment struct {
	ID             int64
	TrackingNumber string
}

// TrackingEvent is news about a shipment. Moving is true once the carrier has the parcel.
type TrackingEvent struct {
	ShipmentID int64
	Moving     bool
}

// Carrier books parcels with GLS and PostNord (Shipmondo).
type Carrier interface {
	Book(ctx context.Context, p Parcel) (Shipment, error)
	// Label is the shipping label as a PDF.
	Label(ctx context.Context, shipmentID int64) ([]byte, error)
	Cancel(ctx context.Context, shipmentID int64) error
	// ParseEvent verifies a webhook's signature and decodes it.
	ParseEvent(payload []byte) (TrackingEvent, error)
}
