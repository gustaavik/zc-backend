package marketplace

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	stripe "github.com/stripe/stripe-go/v86"
	"github.com/stripe/stripe-go/v86/webhook"

	"zencial/internal/auth"
	"zencial/internal/httpx"
	"zencial/internal/views"
)

// Payments runs marketplace checkout with Stripe Connect, "separate charges and transfers":
// the buyer pays Zencial, and the seller is paid out when the buyer confirms receipt
// (or automatically 7 days after shipping). Refunds are possible until then.
type Payments struct {
	DB            *pgxpool.Pool
	Stripe        *stripe.Client
	WebhookSecret string
	BaseURL       string
	FeePercent    int64
	Notify        interface {
		Notify(ctx context.Context, userID, actorID, kind, subjectType, subjectID string)
	}
}

const autoRelease = 7 * 24 * time.Hour

func (p *Payments) Routes(r chi.Router) {
	r.Get("/payments/status", httpx.Handler(p.status).ServeHTTP)
	r.Post("/payments/onboard", httpx.Handler(p.onboard).ServeHTTP)
	r.Post("/listings/{id}/buy", httpx.Handler(p.buy).ServeHTTP)
	r.Get("/orders", httpx.Handler(p.orders).ServeHTTP)
	r.Get("/orders/{id}", httpx.Handler(p.order).ServeHTTP)
	r.Post("/orders/{id}/ship", httpx.Handler(p.ship).ServeHTTP)
	r.Post("/orders/{id}/confirm", httpx.Handler(p.confirm).ServeHTTP)
	r.Post("/orders/{id}/cancel", httpx.Handler(p.cancel).ServeHTTP)
}

func (p *Payments) status(w http.ResponseWriter, r *http.Request) error {
	b, err := views.JSON(r.Context(), p.DB, `select json_build_object('connected', stripe_account_id is not null,
		'payouts_enabled', stripe_payouts_enabled) from users where id = $1`, auth.UserID(r.Context()))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

// onboard creates the seller's Express account on first use and returns Stripe's onboarding link.
func (p *Payments) onboard(w http.ResponseWriter, r *http.Request) error {
	ctx, me := r.Context(), auth.UserID(r.Context())
	var acct *string
	var email string
	if err := p.DB.QueryRow(ctx, `select stripe_account_id, email from users where id = $1`, me).Scan(&acct, &email); err != nil {
		return err
	}
	if acct == nil {
		a, err := p.Stripe.V1Accounts.Create(ctx, &stripe.AccountCreateParams{
			Type: stripe.String("express"), Country: stripe.String("DK"), Email: stripe.String(email),
			Capabilities: &stripe.AccountCreateCapabilitiesParams{Transfers: &stripe.AccountCreateCapabilitiesTransfersParams{Requested: stripe.Bool(true)}},
			Metadata:     map[string]string{"user_id": me},
		})
		if err != nil {
			return err
		}
		if _, err := p.DB.Exec(ctx, `update users set stripe_account_id = $2 where id = $1`, me, a.ID); err != nil {
			return err
		}
		acct = &a.ID
	}
	link, err := p.Stripe.V1AccountLinks.Create(ctx, &stripe.AccountLinkCreateParams{
		Account: acct, Type: stripe.String("account_onboarding"),
		RefreshURL: stripe.String(p.BaseURL + "/settings?stripe=retry"), ReturnURL: stripe.String(p.BaseURL + "/settings?stripe=done"),
	})
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, map[string]string{"url": link.URL})
	return nil
}

func (p *Payments) buy(w http.ResponseWriter, r *http.Request) error {
	ctx, me, listingID := r.Context(), auth.UserID(r.Context()), chi.URLParam(r, "id")
	var title, currency, seller string
	var price int64
	var payouts bool
	err := p.DB.QueryRow(ctx, `select l.title, l.currency, l.price_minor, l.seller_id, u.stripe_payouts_enabled
		from listings l join users u on u.id = l.seller_id where l.id = $1 and l.status = 'active'`, listingID).
		Scan(&title, &currency, &price, &seller, &payouts)
	if err != nil {
		return err
	}
	if seller == me {
		return httpx.Invalid("own_listing")
	}
	if !payouts || price <= 0 {
		return httpx.Invalid("not_buyable")
	}
	fee := price * p.FeePercent / 100
	var orderID string
	err = p.DB.QueryRow(ctx, `insert into orders (listing_id, buyer_id, seller_id, title, amount_minor, fee_minor, currency)
		values ($1, $2, $3, $4, $5, $6, $7) returning id`, listingID, me, seller, title, price, fee, currency).Scan(&orderID)
	if err != nil {
		return err // unique live-order index → 409 "taken": someone is already buying it
	}
	s, err := p.Stripe.V1CheckoutSessions.Create(ctx, &stripe.CheckoutSessionCreateParams{
		Mode:              stripe.String("payment"),
		ClientReferenceID: stripe.String(orderID),
		ExpiresAt:         stripe.Int64(time.Now().Add(30 * time.Minute).Unix()),
		SuccessURL:        stripe.String(p.BaseURL + "/marketplace/orders/" + orderID + "?paid=1"),
		CancelURL:         stripe.String(p.BaseURL + "/marketplace/" + listingID),
		LineItems: []*stripe.CheckoutSessionCreateLineItemParams{{
			Quantity: stripe.Int64(1),
			PriceData: &stripe.CheckoutSessionCreateLineItemPriceDataParams{
				Currency: stripe.String(strings.ToLower(currency)), UnitAmount: stripe.Int64(price),
				ProductData: &stripe.CheckoutSessionCreateLineItemPriceDataProductDataParams{Name: stripe.String(title)},
			},
		}},
		PaymentIntentData: &stripe.CheckoutSessionCreatePaymentIntentDataParams{
			TransferGroup: stripe.String(orderID), Metadata: map[string]string{"order_id": orderID},
		},
	})
	if err != nil {
		p.DB.Exec(ctx, `update orders set status = 'cancelled' where id = $1`, orderID)
		return err
	}
	if _, err := p.DB.Exec(ctx, `update orders set checkout_session = $2 where id = $1`, orderID, s.ID); err != nil {
		return err
	}
	httpx.JSON(w, 200, map[string]string{"url": s.URL, "order_id": orderID})
	return nil
}

var orderJSON = `select json_build_object('id', o.id, 'status', o.status, 'amount_minor', o.amount_minor, 'fee_minor', o.fee_minor,
	'currency', o.currency, 'created_at', o.created_at, 'paid_at', o.paid_at, 'shipped_at', o.shipped_at, 'completed_at', o.completed_at,
	'auto_release_at', o.shipped_at + interval '7 days',
	'role', case when o.buyer_id = $1 then 'buyer' else 'seller' end,
	'listing', json_build_object('id', o.listing_id, 'title', o.title, 'media', ` + views.MediaList("listing_media", "listing_id", "o.listing_id") + `),
	'buyer', case when b.id is not null then ` + views.User("b") + ` end, 'seller', case when s.id is not null then ` + views.User("s") + ` end)
	from orders o left join users b on b.id = o.buyer_id left join users s on s.id = o.seller_id`

func (p *Payments) orders(w http.ResponseWriter, r *http.Request) error {
	b, err := views.JSON(r.Context(), p.DB, views.List(orderJSON+` where $1 in (o.buyer_id, o.seller_id) and o.status <> 'pending'
		order by o.id desc limit 100`), auth.UserID(r.Context()))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

func (p *Payments) order(w http.ResponseWriter, r *http.Request) error {
	b, err := views.JSON(r.Context(), p.DB, orderJSON+` where o.id = $2 and $1 in (o.buyer_id, o.seller_id)`,
		auth.UserID(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

// transition locks the order, checks who may act and from which status, then runs fn.
func (p *Payments) transition(ctx context.Context, orderID, user, role string, from []string, fn func(tx pgx.Tx, o lockedOrder) error) error {
	return pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
		var o lockedOrder
		// Open orders block account deletion, so buyer, seller and listing are present here.
		err := tx.QueryRow(ctx, `select o.id, coalesce(o.listing_id::text, ''), coalesce(o.buyer_id::text, ''), coalesce(o.seller_id::text, ''),
			o.status, o.amount_minor, o.fee_minor, o.currency, coalesce(o.payment_intent, ''), coalesce(u.stripe_account_id, '')
			from orders o left join users u on u.id = o.seller_id where o.id = $1 for update of o`, orderID).
			Scan(&o.ID, &o.ListingID, &o.BuyerID, &o.SellerID, &o.Status, &o.Amount, &o.Fee, &o.Currency, &o.PaymentIntent, &o.SellerAccount)
		if err != nil {
			return err
		}
		if (role == "buyer" && o.BuyerID != user) || (role == "seller" && o.SellerID != user) {
			return httpx.ErrNotFound
		}
		for _, f := range from {
			if o.Status == f {
				return fn(tx, o)
			}
		}
		return httpx.Conflict("order_state")
	})
}

type lockedOrder struct {
	ID, ListingID, BuyerID, SellerID, Status, Currency, PaymentIntent, SellerAccount string
	Amount, Fee                                                                      int64
}

func (p *Payments) ship(w http.ResponseWriter, r *http.Request) error {
	var buyer string
	err := p.transition(r.Context(), chi.URLParam(r, "id"), auth.UserID(r.Context()), "seller", []string{"paid"}, func(tx pgx.Tx, o lockedOrder) error {
		buyer = o.BuyerID
		_, err := tx.Exec(r.Context(), `update orders set status = 'shipped', shipped_at = now() where id = $1`, o.ID)
		return err
	})
	if err != nil {
		return err
	}
	p.Notify.Notify(r.Context(), buyer, auth.UserID(r.Context()), "order", "order", chi.URLParam(r, "id"))
	return p.order(w, r)
}

func (p *Payments) confirm(w http.ResponseWriter, r *http.Request) error {
	if err := p.release(r.Context(), chi.URLParam(r, "id"), auth.UserID(r.Context())); err != nil {
		return err
	}
	return p.order(w, r)
}

// release pays the seller. user "" means the automatic release job.
func (p *Payments) release(ctx context.Context, orderID, user string) error {
	role := "buyer"
	if user == "" {
		role = "system"
	}
	var seller, buyer string
	err := p.transition(ctx, orderID, user, role, []string{"paid", "shipped"}, func(tx pgx.Tx, o lockedOrder) error {
		seller, buyer = o.SellerID, o.BuyerID
		pi, err := p.Stripe.V1PaymentIntents.Retrieve(ctx, o.PaymentIntent, nil)
		if err != nil {
			return err
		}
		params := &stripe.TransferCreateParams{
			Amount: stripe.Int64(o.Amount - o.Fee), Currency: stripe.String(strings.ToLower(o.Currency)),
			Destination: stripe.String(o.SellerAccount), TransferGroup: stripe.String(o.ID),
		}
		if pi.LatestCharge != nil {
			params.SourceTransaction = stripe.String(pi.LatestCharge.ID) // lets the transfer use funds still pending
		}
		params.SetIdempotencyKey("release-" + o.ID)
		t, err := p.Stripe.V1Transfers.Create(ctx, params)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update orders set status = 'completed', completed_at = now(), transfer_id = $2 where id = $1`, o.ID, t.ID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `update listings set status = 'sold' where id = $1`, o.ListingID)
		return err
	})
	if err == nil {
		p.Notify.Notify(ctx, seller, buyer, "order", "order", orderID)
	}
	return err
}

// cancel lets the seller refund a paid order that hasn't shipped.
func (p *Payments) cancel(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var buyer string
	err := p.transition(ctx, chi.URLParam(r, "id"), auth.UserID(ctx), "seller", []string{"paid"}, func(tx pgx.Tx, o lockedOrder) error {
		buyer = o.BuyerID
		params := &stripe.RefundCreateParams{PaymentIntent: stripe.String(o.PaymentIntent)}
		params.SetIdempotencyKey("refund-" + o.ID)
		if _, err := p.Stripe.V1Refunds.Create(ctx, params); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update orders set status = 'refunded' where id = $1`, o.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `update listings set status = 'active' where id = $1 and status = 'reserved'`, o.ListingID)
		return err
	})
	if err != nil {
		return err
	}
	p.Notify.Notify(ctx, buyer, auth.UserID(ctx), "order", "order", chi.URLParam(r, "id"))
	return p.order(w, r)
}

// Webhook handles Stripe events. It is mounted outside auth and verifies the signature.
func (p *Payments) Webhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "too large", http.StatusRequestEntityTooLarge)
		return
	}
	ev, err := webhook.ConstructEvent(body, r.Header.Get("Stripe-Signature"), p.WebhookSecret)
	if err != nil {
		http.Error(w, "bad signature", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	tag, err := p.DB.Exec(ctx, `insert into stripe_events (id) values ($1) on conflict do nothing`, ev.ID)
	if err != nil {
		http.Error(w, "db", http.StatusInternalServerError)
		return
	}
	if tag.RowsAffected() == 0 {
		w.WriteHeader(http.StatusOK) // already handled
		return
	}
	if err := p.handle(ctx, ev); err != nil {
		slog.Error("stripe webhook failed", "type", ev.Type, "id", ev.ID, "err", err)
		p.DB.Exec(ctx, `delete from stripe_events where id = $1`, ev.ID) // let Stripe retry
		http.Error(w, "failed", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (p *Payments) handle(ctx context.Context, ev stripe.Event) error {
	switch ev.Type {
	case "checkout.session.completed":
		var s stripe.CheckoutSession
		if err := s.UnmarshalJSON(ev.Data.Raw); err != nil {
			return err
		}
		if s.PaymentStatus != stripe.CheckoutSessionPaymentStatusPaid || s.PaymentIntent == nil {
			return nil
		}
		var seller, buyer, orderID string
		err := p.DB.QueryRow(ctx, `with o as (update orders set status = 'paid', paid_at = now(), payment_intent = $2
				where checkout_session = $1 and status = 'pending' returning id, listing_id, seller_id, buyer_id),
			l as (update listings set status = 'reserved' where id = (select listing_id from o))
			select id, seller_id, buyer_id from o`, s.ID, s.PaymentIntent.ID).Scan(&orderID, &seller, &buyer)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err == nil {
			p.Notify.Notify(ctx, seller, buyer, "order", "order", orderID)
		}
		return err
	case "checkout.session.expired":
		var s stripe.CheckoutSession
		if err := s.UnmarshalJSON(ev.Data.Raw); err != nil {
			return err
		}
		_, err := p.DB.Exec(ctx, `update orders set status = 'cancelled' where checkout_session = $1 and status = 'pending'`, s.ID)
		return err
	case "account.updated":
		var a stripe.Account
		if err := a.UnmarshalJSON(ev.Data.Raw); err != nil {
			return err
		}
		_, err := p.DB.Exec(ctx, `update users set stripe_payouts_enabled = $2 where stripe_account_id = $1`, a.ID, a.PayoutsEnabled)
		return err
	case "charge.refunded":
		var c stripe.Charge
		if err := c.UnmarshalJSON(ev.Data.Raw); err != nil {
			return err
		}
		if c.PaymentIntent == nil || !c.Refunded {
			return nil
		}
		_, err := p.DB.Exec(ctx, `update orders set status = 'refunded' where payment_intent = $1 and status in ('paid', 'shipped')`, c.PaymentIntent.ID)
		return err
	}
	return nil
}

// RunAutoRelease pays sellers for orders shipped more than 7 days ago without a complaint.
func (p *Payments) RunAutoRelease(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		rows, err := p.DB.Query(ctx, `select id from orders where status = 'shipped' and shipped_at < $1`, time.Now().Add(-autoRelease))
		if err == nil {
			ids, _ := pgx.CollectRows(rows, pgx.RowTo[string])
			for _, id := range ids {
				if err := p.release(ctx, id, ""); err != nil {
					slog.Error("auto release failed", "order", id, "err", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
