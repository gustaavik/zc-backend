// Package httpapi serves listings, orders and the payment webhook over HTTP.
package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"zencial/internal/core"
	"zencial/internal/marketplace"
	"zencial/internal/platform/httpx"
)

type Handler struct {
	Listings *marketplace.ListingService
	Payments *marketplace.PaymentService // nil when payments aren't configured
}

func (h *Handler) Routes(r chi.Router) {
	r.Get("/listings", httpx.Handler(h.list).ServeHTTP)
	r.Post("/listings", httpx.Handler(h.create).ServeHTTP)
	r.Get("/listings/{id}", httpx.Handler(h.get).ServeHTTP)
	r.Patch("/listings/{id}", httpx.Handler(h.update).ServeHTTP)
	r.Delete("/listings/{id}", httpx.Handler(h.delete).ServeHTTP)
	r.Get("/me/address", httpx.Handler(h.address).ServeHTTP)
	r.Put("/me/address", httpx.Handler(h.saveAddress).ServeHTTP)
	r.Delete("/me/address", httpx.Handler(h.deleteAddress).ServeHTTP)
	if h.Payments == nil {
		return
	}
	r.Get("/payments/status", httpx.Handler(h.status).ServeHTTP)
	r.Post("/payments/onboard", httpx.Handler(h.onboard).ServeHTTP)
	r.Get("/listings/{id}/shipping", httpx.Handler(h.shipping).ServeHTTP)
	r.Post("/listings/{id}/buy", httpx.Handler(h.buy).ServeHTTP)
	r.Get("/orders", httpx.Handler(h.orders).ServeHTTP)
	r.Get("/orders/{id}", httpx.Handler(h.order).ServeHTTP)
	r.Post("/orders/{id}/label", httpx.Handler(h.transition(h.Payments.BookLabel)).ServeHTTP)
	r.Get("/orders/{id}/label", httpx.Handler(h.label).ServeHTTP)
	r.Post("/orders/{id}/ship", httpx.Handler(h.transition(h.Payments.Ship)).ServeHTTP)
	r.Post("/orders/{id}/confirm", httpx.Handler(h.transition(h.Payments.Confirm)).ServeHTTP)
	r.Post("/orders/{id}/cancel", httpx.Handler(h.transition(h.Payments.Cancel)).ServeHTTP)
}

func one(w http.ResponseWriter, l marketplace.Listing, err error) error {
	if err != nil {
		return err
	}
	return httpx.OK(w, ListingOf(l))
}

// list filters: ?q, ?category, ?seller=<id>, ?community=<id>, ?min, ?max (minor units), ?before.
func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	minP, _ := strconv.ParseInt(q.Get("min"), 10, 64)
	maxP, _ := strconv.ParseInt(q.Get("max"), 10, 64)
	ls, err := h.Listings.List(r.Context(), marketplace.ListingQuery{Q: q.Get("q"), Category: q.Get("category"), Seller: q.Get("seller"),
		Community: q.Get("community"), Viewer: httpx.Me(r), Min: minP, Max: maxP, Page: httpx.Page(r)})
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(ls, ListingOf))
}

type input struct {
	Title        *string  `json:"title"`
	Description  *string  `json:"description"`
	PriceMinor   *int64   `json:"price_minor"`
	Currency     *string  `json:"currency"`
	Category     *string  `json:"category"`
	Condition    *string  `json:"condition"`
	Location     *string  `json:"location"`
	Status       *string  `json:"status"`
	ParcelSize   *string  `json:"parcel_size"`
	MediaIDs     []string `json:"media_ids"`
	CommunityIDs []string `json:"community_ids"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) error {
	var in input
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	l, err := h.Listings.Create(r.Context(), httpx.Me(r), marketplace.ListingFields(in))
	return one(w, l, err)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	l, err := h.Listings.Get(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
	return one(w, l, err)
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) error {
	var in input
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	l, err := h.Listings.Update(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), marketplace.ListingFields(in))
	return one(w, l, err)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) error {
	if err := h.Listings.Delete(r.Context(), httpx.Me(r), chi.URLParam(r, "id")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (h *Handler) status(w http.ResponseWriter, r *http.Request) error {
	connected, payouts, err := h.Payments.Status(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]bool{"connected": connected, "payouts_enabled": payouts})
}

func (h *Handler) onboard(w http.ResponseWriter, r *http.Request) error {
	url, err := h.Payments.Onboard(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]string{"url": url})
}

type address struct {
	Name       string `json:"name"`
	Line1      string `json:"line1"`
	Line2      string `json:"line2"`
	PostalCode string `json:"postal_code"`
	City       string `json:"city"`
	Country    string `json:"country"`
	Phone      string `json:"phone"`
}

// address is null until the user saves one.
func (h *Handler) address(w http.ResponseWriter, r *http.Request) error {
	a, err := h.Listings.Address(r.Context(), httpx.Me(r))
	if errors.Is(err, core.ErrNotFound) {
		return httpx.OK(w, nil)
	}
	if err != nil {
		return err
	}
	return httpx.OK(w, address(a))
}

func (h *Handler) saveAddress(w http.ResponseWriter, r *http.Request) error {
	var in address
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	a, err := h.Listings.SaveAddress(r.Context(), httpx.Me(r), marketplace.Address(in))
	if err != nil {
		return err
	}
	return httpx.OK(w, address(a))
}

func (h *Handler) deleteAddress(w http.ResponseWriter, r *http.Request) error {
	if err := h.Listings.DeleteAddress(r.Context(), httpx.Me(r)); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

type shippingOption struct {
	Carrier    string `json:"carrier"`
	PriceMinor int64  `json:"price_minor"`
}

// shipping lists what sending the listing to ?country costs.
func (h *Handler) shipping(w http.ResponseWriter, r *http.Request) error {
	os, err := h.Payments.ShippingOptions(r.Context(), httpx.Me(r), chi.URLParam(r, "id"), r.URL.Query().Get("country"))
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(os, func(o marketplace.ShippingOption) shippingOption { return shippingOption{o.Carrier, o.PriceMinor} }))
}

func (h *Handler) label(w http.ResponseWriter, r *http.Request) error {
	id := chi.URLParam(r, "id")
	pdf, err := h.Payments.Label(r.Context(), httpx.Me(r), id)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="zencial-label.pdf"`)
	w.Header().Set("Cache-Control", "no-store") // it has both home addresses on it
	_, err = w.Write(pdf)
	return err
}

func (h *Handler) buy(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Address     address `json:"address"`
		Carrier     string  `json:"carrier"`
		SaveAddress bool    `json:"save_address"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	id, url, err := h.Payments.Buy(r.Context(), httpx.Me(r), chi.URLParam(r, "id"),
		marketplace.Purchase{Address: marketplace.Address(in.Address), Carrier: in.Carrier, SaveAddress: in.SaveAddress})
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]string{"url": url, "order_id": id})
}

func (h *Handler) orders(w http.ResponseWriter, r *http.Request) error {
	me := httpx.Me(r)
	os, err := h.Payments.List(r.Context(), me)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Map(os, func(o marketplace.Order) order { return orderOf(o, me) }))
}

func (h *Handler) order(w http.ResponseWriter, r *http.Request) error {
	o, err := h.Payments.Get(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	return httpx.OK(w, orderOf(o, httpx.Me(r)))
}

// transition serves POST /orders/{id}/<action> for ship, confirm and cancel.
func (h *Handler) transition(fn func(ctx context.Context, user, id string) (marketplace.Order, error)) httpx.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		o, err := fn(r.Context(), httpx.Me(r), chi.URLParam(r, "id"))
		if err != nil {
			return err
		}
		return httpx.OK(w, orderOf(o, httpx.Me(r)))
	}
}

// Webhook receives payment events and TrackingWebhook the carriers' scans. Both are mounted outside auth; the signature proves the sender.
func (h *Handler) Webhook(w http.ResponseWriter, r *http.Request) {
	receive(w, r, func(body []byte) error {
		return h.Payments.HandleWebhook(r.Context(), body, r.Header.Get("Stripe-Signature"))
	})
}

func (h *Handler) TrackingWebhook(w http.ResponseWriter, r *http.Request) {
	receive(w, r, func(body []byte) error { return h.Payments.HandleTracking(r.Context(), body) })
}

func receive(w http.ResponseWriter, r *http.Request, handle func(body []byte) error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "too large", http.StatusRequestEntityTooLarge)
		return
	}
	switch err := handle(body); {
	case errors.Is(err, marketplace.ErrBadSignature):
		http.Error(w, "bad signature", http.StatusBadRequest)
	case err != nil:
		slog.Error("webhook failed", "path", r.URL.Path, "err", err)
		http.Error(w, "failed", http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusOK)
	}
}

type Listing struct {
	ID          string        `json:"id"`
	Title       string        `json:"title"`
	Description string        `json:"description"`
	PriceMinor  int64         `json:"price_minor"`
	Currency    string        `json:"currency"`
	Category    string        `json:"category"`
	Condition   string        `json:"condition"`
	Location    string        `json:"location"`
	Status      string        `json:"status"`
	CreatedAt   time.Time     `json:"created_at"`
	Seller      httpx.User    `json:"seller"`
	Media       []httpx.Media `json:"media"`
	Buyable     bool          `json:"buyable"`
	ParcelSize  string        `json:"parcel_size"`
	Communities []community   `json:"communities"`
}

type community struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

func ListingOf(l marketplace.Listing) Listing {
	return Listing{l.ID, l.Title, l.Description, l.PriceMinor, l.Currency, l.Category, l.Condition, l.Location, l.Status, l.CreatedAt,
		httpx.UserOf(l.Seller), httpx.MediaList(l.Media), l.Buyable(), l.ParcelSize,
		httpx.Map(l.Communities, func(c marketplace.CommunityRef) community { return community(c) })}
}

type order struct {
	ID            string      `json:"id"`
	Status        string      `json:"status"`
	AmountMinor   int64       `json:"amount_minor"`
	FeeMinor      int64       `json:"fee_minor"`
	ShippingMinor int64       `json:"shipping_minor"`
	Currency      string      `json:"currency"`
	CreatedAt     time.Time   `json:"created_at"`
	PaidAt        *time.Time  `json:"paid_at"`
	ShippedAt     *time.Time  `json:"shipped_at"`
	CompletedAt   *time.Time  `json:"completed_at"`
	AutoReleaseAt *time.Time  `json:"auto_release_at"`
	AutoRefundAt  *time.Time  `json:"auto_refund_at"`
	Role          string      `json:"role"`
	Listing       listingRef  `json:"listing"`
	Buyer         *httpx.User `json:"buyer"`
	Seller        *httpx.User `json:"seller"`
	Shipping      *shipping   `json:"shipping"`
}

// shipping is null on orders the seller ships by hand.
type shipping struct {
	Carrier        string `json:"carrier"`
	Labelled       bool   `json:"labelled"`
	TrackingNumber string `json:"tracking_number"`
	TrackingURL    string `json:"tracking_url"`
}

type listingRef struct {
	ID    *string       `json:"id"`
	Title string        `json:"title"`
	Media []httpx.Media `json:"media"`
}

func orderOf(o marketplace.Order, viewer string) order {
	var sh *shipping
	if s := o.Shipping; s != nil {
		sh = &shipping{s.Carrier, s.ShipmentID != 0, s.TrackingNumber, s.TrackingURL()}
	}
	return order{o.ID, o.Status, o.AmountMinor, o.FeeMinor, o.ShippingMinor, o.Currency, o.CreatedAt, o.PaidAt, o.ShippedAt, o.CompletedAt, o.AutoReleaseAt(), o.AutoRefundAt(),
		o.RoleOf(viewer), listingRef{o.ListingID, o.Title, httpx.MediaList(o.ListingMedia)}, httpx.UserOrNil(o.Buyer), httpx.UserOrNil(o.Seller), sh}
}
