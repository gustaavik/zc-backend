package postgres

import (
	"context"
	"errors"
	"slices"
	"time"

	"zencial/internal/core"
	"zencial/internal/marketplace"
	"zencial/internal/platform/pg"
)

// Orders never updates an order row: each change of state appends to order_events, and reads go through
// the order_state view that folds those events (migration 0003). The database refuses updates and deletes.
type Orders struct{ DB pg.DB }

var _ marketplace.OrderRepository = Orders{}

func firstErr(err error) error {
	if err != nil {
		return err
	}
	return core.ErrNotFound
}

func (r Orders) Tx(ctx context.Context, fn func(marketplace.OrderRepository) error) error {
	return r.DB.Tx(ctx, func(tx pg.DB) error { return fn(Orders{tx}) })
}

func (r Orders) StripeAccount(ctx context.Context, user string) (acct *string, email string, err error) {
	err = r.DB.QueryRow(ctx, `select stripe_account_id, email from users where id = $1`, user).Scan(&acct, &email)
	return
}

func (r Orders) SetStripeAccount(ctx context.Context, user, account string) error {
	_, err := r.DB.Exec(ctx, `update users set stripe_account_id = $2 where id = $1`, user, account)
	return err
}

func (r Orders) PaymentStatus(ctx context.Context, user string) (connected, payouts bool, err error) {
	err = r.DB.QueryRow(ctx, `select stripe_account_id is not null, stripe_payouts_enabled from users where id = $1`, user).Scan(&connected, &payouts)
	return
}

// event appends one state change to order id.
func (r Orders) event(ctx context.Context, id, status string) error {
	_, err := r.DB.Exec(ctx, `insert into order_events (order_id, status) values ($1, $2)`, id, status)
	return err
}

func (r Orders) Create(ctx context.Context, o marketplace.NewOrder) (id string, err error) {
	err = r.DB.Tx(ctx, func(tx pg.DB) error {
		if err := tx.QueryRow(ctx, `insert into orders (listing_id, buyer_id, seller_id, title, amount_minor, fee_minor, currency, shipping_minor)
			values ($1, $2, $3, $4, $5, $6, $7, $8) returning id`, o.ListingID, o.BuyerID, o.SellerID, o.Title, o.Amount, o.Fee, o.Currency, o.ShippingMinor).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `insert into order_shipping (order_id, carrier, product_code, service_codes, parcel_size) values ($1, $2, $3, $4, $5)`,
			id, o.Shipping.Carrier, o.Shipping.Product, o.Shipping.Services, o.Shipping.ParcelSize); err != nil {
			return err
		}
		for _, p := range []struct {
			role, user string
			a          marketplace.Address
		}{{"buyer", o.BuyerID, o.To}, {"seller", o.SellerID, o.From}} {
			if _, err := tx.Exec(ctx, `insert into order_addresses (order_id, role, user_id, name, line1, line2, postal_code, city, country, phone)
				values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`, id, p.role, p.user,
				p.a.Name, p.a.Line1, p.a.Line2, p.a.PostalCode, p.a.City, p.a.Country, p.a.Phone); err != nil {
				return err
			}
		}
		return Orders{tx}.event(ctx, id, "pending")
	})
	return
}

func (r Orders) SetCheckout(ctx context.Context, id, session string) error {
	_, err := r.DB.Exec(ctx, `insert into order_events (order_id, status, checkout_session) values ($1, 'pending', $2)`, id, session)
	return err
}

func (r Orders) Cancel(ctx context.Context, id string) error { return r.event(ctx, id, "cancelled") }

// shippingCols reads order_shipping sh, left joined; scan them with nullShipping.
const shippingCols = `sh.carrier, coalesce(sh.product_code, ''), coalesce(sh.service_codes, ''), coalesce(sh.parcel_size, ''),
	coalesce(sh.tracking_number, ''), coalesce(sh.shipment_id, 0), sh.booked_at`

type nullShipping struct {
	carrier *string
	s       marketplace.Shipping
}

func (n *nullShipping) dest() []any {
	return []any{&n.carrier, &n.s.Product, &n.s.Services, &n.s.ParcelSize, &n.s.TrackingNumber, &n.s.ShipmentID, &n.s.BookedAt}
}

func (n nullShipping) ref() *marketplace.Shipping {
	if n.carrier == nil {
		return nil
	}
	n.s.Carrier = *n.carrier
	return &n.s
}

var selectOrder = `select o.id, o.status, o.amount_minor, o.fee_minor, o.currency, o.created_at, o.paid_at, o.shipped_at, o.completed_at,
	o.listing_id, o.title, o.shipping_minor, ` + shippingCols + `, ` + pg.UserCols("b") + `, ` + pg.UserCols("s") + `
	from order_state o left join users b on b.id = o.buyer_id left join users s on s.id = o.seller_id left join order_shipping sh on sh.order_id = o.id`

func (r Orders) list(ctx context.Context, sql string, args ...any) ([]marketplace.Order, error) {
	os, err := pg.List(ctx, r.DB, func(row pg.Row) (o marketplace.Order, err error) {
		var b, s pg.NullUser
		var sh nullShipping
		dest := []any{&o.ID, &o.Status, &o.AmountMinor, &o.FeeMinor, &o.Currency, &o.CreatedAt, &o.PaidAt, &o.ShippedAt, &o.CompletedAt, &o.ListingID, &o.Title, &o.ShippingMinor}
		err = row.Scan(slices.Concat(dest, sh.dest(), b.Dest(), s.Dest())...)
		o.Buyer, o.Seller, o.Shipping = b.Ref(), s.Ref(), sh.ref()
		return
	}, sql, args...)
	if err != nil || len(os) == 0 {
		return os, err
	}
	var ids []string
	for _, o := range os {
		if o.ListingID != nil {
			ids = append(ids, *o.ListingID)
		}
	}
	media, err := pg.Media(ctx, r.DB, "listing_media", "listing_id", ids)
	for i, o := range os {
		if o.ListingID != nil {
			os[i].ListingMedia = media[*o.ListingID]
		}
	}
	return os, err
}

func (r Orders) List(ctx context.Context, user string) ([]marketplace.Order, error) {
	return r.list(ctx, selectOrder+` where $1 in (o.buyer_id, o.seller_id) and o.status <> 'pending' order by o.id desc limit 100`, user)
}

func (r Orders) Get(ctx context.Context, user, id string) (marketplace.Order, error) {
	os, err := r.list(ctx, selectOrder+` where o.id = $2 and $1 in (o.buyer_id, o.seller_id)`, user, id)
	if err != nil || len(os) == 0 {
		return marketplace.Order{}, firstErr(err)
	}
	return os[0], nil
}

// disputed is true for an order o that is on hold.
const disputed = `exists (select 1 from order_disputes d where d.order_id = o.id)`

// Lock must run inside Tx. Open orders block account deletion, so buyer, seller and listing are present.
func (r Orders) Lock(ctx context.Context, id string) (o marketplace.LockedOrder, err error) {
	if _, err = r.DB.Exec(ctx, `select 1 from orders where id = $1 for update`, id); err != nil {
		return
	}
	var sh nullShipping
	err = r.DB.QueryRow(ctx, `select o.id, coalesce(o.listing_id::text, ''), coalesce(o.buyer_id::text, ''), coalesce(o.seller_id::text, ''),
		o.status, o.amount_minor, o.fee_minor, o.currency, coalesce(o.payment_intent, ''), coalesce(u.stripe_account_id, ''), `+disputed+`, `+shippingCols+`
		from order_state o left join users u on u.id = o.seller_id left join order_shipping sh on sh.order_id = o.id where o.id = $1`, id).
		Scan(append([]any{&o.ID, &o.ListingID, &o.BuyerID, &o.SellerID, &o.Status, &o.Amount, &o.Fee, &o.Currency, &o.PaymentIntent, &o.SellerAccount, &o.Disputed}, sh.dest()...)...)
	o.Shipping = sh.ref()
	return
}

func (r Orders) MarkShipped(ctx context.Context, id string) error { return r.event(ctx, id, "shipped") }

func (r Orders) Complete(ctx context.Context, o marketplace.LockedOrder, transferID string) error {
	if _, err := r.DB.Exec(ctx, `insert into order_events (order_id, status, transfer_id) values ($1, 'completed', $2)`, o.ID, transferID); err != nil {
		return err
	}
	_, err := r.DB.Exec(ctx, `update listings set status = 'sold' where id = $1`, o.ListingID)
	return err
}

func (r Orders) Refund(ctx context.Context, o marketplace.LockedOrder) error {
	if err := r.event(ctx, o.ID, "refunded"); err != nil {
		return err
	}
	_, err := r.DB.Exec(ctx, `update listings set status = 'active' where id = $1 and status = 'reserved'`, o.ListingID)
	return err
}

func (r Orders) ShippedBefore(ctx context.Context, t time.Time) ([]string, error) {
	return pg.Strings(ctx, r.DB, `select o.id from order_state o where o.status = 'shipped' and o.shipped_at < $1 and not `+disputed, t)
}

func (r Orders) UnshippedSince(ctx context.Context, t, booked time.Time) ([]string, error) {
	return pg.Strings(ctx, r.DB, `select o.id from order_state o left join order_shipping sh on sh.order_id = o.id
		where o.status = 'paid' and o.paid_at < $1 and (sh.booked_at is null or sh.booked_at < $2) and not `+disputed, t, booked)
}

func (r Orders) CancelStale(ctx context.Context, t time.Time) error {
	_, err := r.DB.Exec(ctx, `insert into order_events (order_id, status)
		select id, 'cancelled' from order_state where status = 'pending' and checkout_session is null and created_at < $1`, t)
	return err
}

func (r Orders) Parcel(ctx context.Context, orderID string) (p marketplace.Parcel, err error) {
	var size string
	err = r.DB.QueryRow(ctx, `select sh.order_id, sh.product_code, sh.service_codes, sh.parcel_size, fu.email, tu.email,
			f.name, f.line1, f.line2, f.postal_code, f.city, f.country, f.phone, t.name, t.line1, t.line2, t.postal_code, t.city, t.country, t.phone
		from order_shipping sh
		join order_addresses f on f.order_id = sh.order_id and f.role = 'seller' join users fu on fu.id = f.user_id
		join order_addresses t on t.order_id = sh.order_id and t.role = 'buyer' join users tu on tu.id = t.user_id
		where sh.order_id = $1`, orderID).
		Scan(slices.Concat([]any{&p.OrderID, &p.Product, &p.Services, &size, &p.FromEmail, &p.ToEmail}, addressDest(&p.From), addressDest(&p.To))...)
	p.Grams = marketplace.MaxGrams[size]
	return
}

func (r Orders) SetShipment(ctx context.Context, orderID string, s marketplace.Shipment) error {
	_, err := r.DB.Exec(ctx, `update order_shipping set shipment_id = $2, tracking_number = $3, booked_at = now() where order_id = $1`, orderID, s.ID, s.TrackingNumber)
	return err
}

func (r Orders) PaidByShipment(ctx context.Context, shipmentID int64) (id string, err error) {
	err = r.DB.QueryRow(ctx, `select o.id from order_state o join order_shipping sh on sh.order_id = o.id where sh.shipment_id = $1 and o.status = 'paid'`, shipmentID).Scan(&id)
	return
}

func (r Orders) PurgeAddresses(ctx context.Context, t time.Time) error {
	_, err := r.DB.Exec(ctx, `delete from order_addresses a using order_state o where o.id = a.order_id and o.status in ('completed', 'cancelled', 'refunded')
		and not exists (select 1 from order_events e where e.order_id = o.id and e.created_at >= $1)`, t)
	return err
}

func (r Orders) ClaimEvent(ctx context.Context, id string) (bool, error) {
	n, err := r.DB.Exec(ctx, `insert into stripe_events (id) values ($1) on conflict do nothing`, id)
	return n == 1, err
}

func (r Orders) MarkPaid(ctx context.Context, orderID, paymentIntent string) (o marketplace.LockedOrder, ok bool, err error) {
	err = r.DB.QueryRow(ctx, `with e as (insert into order_events (order_id, status, payment_intent)
			select id, 'paid', $2 from order_state where id = $1::uuid and status = 'pending'
			returning order_id),
		o as (select x.id, x.listing_id, x.seller_id, x.buyer_id from orders x join e on e.order_id = x.id),
		l as (update listings set status = 'reserved' where id = (select listing_id from o))
		select id, seller_id, buyer_id from o`, orderID, paymentIntent).Scan(&o.ID, &o.SellerID, &o.BuyerID)
	if errors.Is(err, core.ErrNotFound) {
		return o, false, nil
	}
	return o, err == nil, err
}

func (r Orders) ExpireCheckout(ctx context.Context, orderID string) error {
	_, err := r.DB.Exec(ctx, `insert into order_events (order_id, status)
		select id, 'cancelled' from order_state where id = $1::uuid and status = 'pending'`, orderID)
	return err
}

func (r Orders) SetPayouts(ctx context.Context, account string, enabled bool) error {
	_, err := r.DB.Exec(ctx, `update users set stripe_payouts_enabled = $2 where stripe_account_id = $1`, account, enabled)
	return err
}

func (r Orders) RefundedByProvider(ctx context.Context, paymentIntent string) error {
	// Same effect as Refund: the listing is for sale again.
	_, err := r.DB.Exec(ctx, `with e as (insert into order_events (order_id, status)
			select id, 'refunded' from order_state where id in (select order_id from order_events where payment_intent = $1) and status in ('paid', 'shipped')
			returning order_id)
		update listings set status = 'active' where status = 'reserved' and id in (select listing_id from orders where id in (select order_id from e))`, paymentIntent)
	return err
}

func (r Orders) SetDisputed(ctx context.Context, paymentIntent string, disputed bool) error {
	q := `delete from order_disputes where order_id in (select order_id from order_events where payment_intent = $1)`
	if disputed {
		q = `insert into order_disputes (order_id) select order_id from order_events where payment_intent = $1 on conflict do nothing`
	}
	_, err := r.DB.Exec(ctx, q, paymentIntent)
	return err
}
