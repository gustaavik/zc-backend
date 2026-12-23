// Package httpapi serves the supporter membership and its Stripe webhook over HTTP.
package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/time/rate"

	"zencial/internal/membership"
	"zencial/internal/platform/httpx"
)

type Handler struct{ Svc *membership.Service }

func (h *Handler) Routes(r chi.Router) {
	r.Get("/me/membership", member(h.Svc.Member))
	r.With(httpx.Limit(rate.Every(6*time.Second), 10, httpx.Me)).Group(func(r chi.Router) { // these call Stripe
		r.Post("/me/membership/sync", member(h.Svc.Sync))
		r.Post("/me/membership/withdraw", member(h.Svc.Withdraw))
		r.Post("/me/membership/checkout", httpx.Handler(h.checkout).ServeHTTP)
		r.Post("/me/membership/portal", httpx.Handler(h.portal).ServeHTTP)
	})
}

type status struct {
	Prices       map[string]int64 `json:"prices"`
	Currency     string           `json:"currency"`
	Status       string           `json:"status"` // empty when not a member
	Interval     string           `json:"interval"`
	PeriodEnd    *time.Time       `json:"period_end"`
	Cancels      bool             `json:"cancels"`
	Withdrawable bool             `json:"withdrawable"`
}

func member(get func(ctx context.Context, userID string) (membership.Member, error)) http.HandlerFunc {
	return httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		m, err := get(r.Context(), httpx.Me(r))
		if err != nil {
			return err
		}
		out := status{Prices: membership.Prices, Currency: membership.Currency}
		if s := m.Subscription; s.Live() {
			out.Status, out.Interval, out.PeriodEnd = s.Status, s.Interval, &s.PeriodEnd
			out.Cancels, out.Withdrawable = s.Cancels, s.Withdrawable(time.Now())
		}
		return httpx.OK(w, out)
	}).ServeHTTP
}

type link struct {
	URL string `json:"url"`
}

func (h *Handler) checkout(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Interval string }
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	url, err := h.Svc.Checkout(r.Context(), httpx.Me(r), in.Interval)
	if err != nil {
		return err
	}
	return httpx.OK(w, link{url})
}

func (h *Handler) portal(w http.ResponseWriter, r *http.Request) error {
	url, err := h.Svc.Portal(r.Context(), httpx.Me(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, link{url})
}

func (h *Handler) Webhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "too large", http.StatusRequestEntityTooLarge)
		return
	}
	switch err := h.Svc.HandleWebhook(r.Context(), body, r.Header.Get("Stripe-Signature")); {
	case errors.Is(err, membership.ErrBadSignature):
		http.Error(w, "bad signature", http.StatusBadRequest)
	case err != nil:
		slog.Error("webhook failed", "path", r.URL.Path, "err", err)
		http.Error(w, "failed", http.StatusInternalServerError)
	}
}
