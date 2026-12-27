// Package marketplace handles listings and, with Stripe Connect, orders between buyer and seller.
package marketplace

import (
	"context"
	"slices"
	"time"

	"zencial/internal/core"
)

var Categories = []string{"electronics", "home", "clothing", "vehicles", "sports", "kids", "hobby", "books", "garden", "other"}

type Listing struct {
	ID, Title, Description                  string
	PriceMinor                              int64 // øre / cent
	Currency, Category, Condition, Location string
	Status                                  string // active, reserved, sold
	CreatedAt                               time.Time
	Seller                                  core.UserRef
	SellerPayouts                           bool           // the seller can be paid through Stripe
	SellerCountry                           string         // from the seller's saved address; empty without one
	ParcelSize                              string         // s, m or l; empty is local pickup only
	Communities                             []CommunityRef // the groups it's posted to that the viewer can see; only set by Get
	Media                                   []core.MediaRef
}

type CommunityRef struct{ ID, Slug, Name string }

// Buyable is true when the listing can be ordered in the app and shipped, rather than arranged by message.
// Only Scandinavian addresses can be saved, so a seller elsewhere never has a SellerCountry.
func (l Listing) Buyable() bool {
	return l.Status == "active" && l.SellerPayouts && l.PriceMinor > 0 && l.ParcelSize != "" && l.SellerCountry != ""
}

// ListingFields is a new listing or a partial edit; nil fields stay. MediaIDs replaces the images when not nil.
type ListingFields struct {
	Title, Description                              *string
	PriceMinor                                      *int64
	Currency, Category, Condition, Location, Status *string
	ParcelSize                                      *string
	MediaIDs                                        []string
	CommunityIDs                                    []string // set on create only; a listing's groups can't change
}

// ListingQuery filters listings. Sold items only show when filtering by Seller.
type ListingQuery struct {
	Q, Category, Seller string
	Community, Viewer   string // a Community's listings show to Viewer if the group is public or they're a member; blocks apply
	Min, Max            int64  // minor units; Max 0 means no limit
	core.Page
}

type Order struct {
	ID, Status                     string // pending, paid, shipped, completed, cancelled, refunded
	AmountMinor, FeeMinor          int64  // the item; the buyer also paid ShippingMinor
	ShippingMinor                  int64
	Currency                       string
	CreatedAt                      time.Time
	PaidAt, ShippedAt, CompletedAt *time.Time
	ListingID                      *string // nil once the listing is deleted; Title is a snapshot
	Title                          string
	ListingMedia                   []core.MediaRef
	Buyer, Seller                  *core.UserRef // nil once that account is deleted
	Shipping                       *Shipping     // nil on orders the seller ships by hand (from before labels)
}

// AutoRelease is when the seller gets paid if the buyer doesn't confirm or complain.
const AutoRelease = 7 * 24 * time.Hour

// AutoRefund is when the buyer gets the money back if the seller never marks a paid order as shipped.
const AutoRefund = 14 * 24 * time.Hour

// LabelGrace is how long a booked parcel has to be scanned by the carrier, when that ends after AutoRefund.
// Tracking arrives about once a day, so a parcel handed in on the last day must not be refunded.
const LabelGrace = 7 * 24 * time.Hour

// AddressRetention is how long an order's addresses are kept after it ends, for claims.
const AddressRetention = 90 * 24 * time.Hour

func (o Order) AutoRefundAt() *time.Time {
	if o.PaidAt == nil {
		return nil
	}
	t := o.PaidAt.Add(AutoRefund)
	if o.Shipping != nil && o.Shipping.BookedAt != nil {
		if g := o.Shipping.BookedAt.Add(LabelGrace); g.After(t) {
			t = g
		}
	}
	return &t
}

func (o Order) AutoReleaseAt() *time.Time {
	if o.ShippedAt == nil {
		return nil
	}
	t := o.ShippedAt.Add(AutoRelease)
	return &t
}

// RoleOf says whether user is the buyer or the seller.
func (o Order) RoleOf(user string) string {
	if o.Buyer != nil && o.Buyer.ID == user {
		return "buyer"
	}
	return "seller"
}

// LockedOrder is an order row held for update while it changes state.
type LockedOrder struct {
	ID, ListingID, BuyerID, SellerID, Status, Currency, PaymentIntent, SellerAccount string
	Amount, Fee                                                                      int64
	Shipping                                                                         *Shipping // nil when shipped by hand
	Disputed                                                                         bool      // the buyer's bank is deciding: move no money
}

type NewOrder struct {
	ListingID, BuyerID, SellerID, Title, Currency string
	Amount, Fee, ShippingMinor                    int64
	Shipping                                      Shipping
	From, To                                      Address
}

// Purchase is what the buyer fills in at checkout.
type Purchase struct {
	Address     Address
	Carrier     string
	SaveAddress bool
}

type ListingRepository interface {
	List(ctx context.Context, q ListingQuery) ([]Listing, error)
	Search(ctx context.Context, viewer, q string, limit int) ([]Listing, error)
	// Get finds nothing when the seller and viewer have a block between them.
	Get(ctx context.Context, viewer, id string) (Listing, error)
	OwnsImages(ctx context.Context, user string, ids []string) (bool, error)
	Create(ctx context.Context, seller string, f ListingFields) (string, error)
	Update(ctx context.Context, id string, f ListingFields) error
	SellerID(ctx context.Context, id string) (string, error)
	HasOpenOrder(ctx context.Context, id string) (bool, error)
	IsAdmin(ctx context.Context, user string) (bool, error)
	// Communities lists the listing's groups that viewer can see: public ones, and private ones they're in.
	Communities(ctx context.Context, viewer, id string) ([]CommunityRef, error)
	MemberOfAll(ctx context.Context, user string, communityIDs []string) (bool, error)
	Delete(ctx context.Context, id string) error

	// Address is the user's saved address, or ErrNotFound.
	Address(ctx context.Context, user string) (Address, error)
	SaveAddress(ctx context.Context, user string, a Address) error
	DeleteAddress(ctx context.Context, user string) error
}

type OrderRepository interface {
	// Tx runs fn with a repository bound to one transaction.
	Tx(ctx context.Context, fn func(OrderRepository) error) error

	StripeAccount(ctx context.Context, user string) (account *string, email string, err error)
	SetStripeAccount(ctx context.Context, user, account string) error
	PaymentStatus(ctx context.Context, user string) (connected, payouts bool, err error)

	// Create fails with a conflict while the listing has another live order.
	Create(ctx context.Context, o NewOrder) (string, error)
	SetCheckout(ctx context.Context, id, session string) error
	Cancel(ctx context.Context, id string) error
	List(ctx context.Context, user string) ([]Order, error)
	Get(ctx context.Context, user, id string) (Order, error)

	Lock(ctx context.Context, id string) (LockedOrder, error)
	MarkShipped(ctx context.Context, id string) error
	Complete(ctx context.Context, o LockedOrder, transferID string) error
	Refund(ctx context.Context, o LockedOrder) error
	ShippedBefore(ctx context.Context, t time.Time) ([]string, error)
	// UnshippedSince lists orders paid before t that are still waiting to be shipped, unless a label was booked after booked.
	UnshippedSince(ctx context.Context, t, booked time.Time) ([]string, error)
	// CancelStale cancels orders older than t that never got a checkout, so nobody can pay for them.
	CancelStale(ctx context.Context, t time.Time) error

	// Parcel is what the carrier needs to know about an order.
	Parcel(ctx context.Context, orderID string) (Parcel, error)
	SetShipment(ctx context.Context, orderID string, s Shipment) error
	// PaidByShipment finds the order waiting for this shipment to be handed in, or ErrNotFound.
	PaidByShipment(ctx context.Context, shipmentID int64) (string, error)
	// PurgeAddresses deletes the addresses of orders that ended before t.
	PurgeAddresses(ctx context.Context, t time.Time) error

	// ClaimEvent records a payment event; false means it was handled before.
	ClaimEvent(ctx context.Context, id string) (bool, error)
	// MarkPaid moves a pending order to paid and reserves the listing; ok is false if it wasn't pending.
	MarkPaid(ctx context.Context, orderID, paymentIntent string) (o LockedOrder, ok bool, err error)
	ExpireCheckout(ctx context.Context, orderID string) error
	SetPayouts(ctx context.Context, account string, enabled bool) error
	RefundedByProvider(ctx context.Context, paymentIntent string) error
	// SetDisputed marks the payment's order as disputed, or as no longer disputed.
	SetDisputed(ctx context.Context, paymentIntent string, disputed bool) error
}

// PaymentGateway is the payment provider (Stripe Connect).
type PaymentGateway interface {
	CreateAccount(ctx context.Context, userID, email, country string) (string, error)
	OnboardingURL(ctx context.Context, account, refreshURL, returnURL string) (string, error)
	Checkout(ctx context.Context, c Checkout) (sessionID, url string, err error)
	// Transfer pays the seller; it is idempotent per order.
	Transfer(ctx context.Context, t Transfer) (string, error)
	Refund(ctx context.Context, orderID, paymentIntent string) error
	// ParseEvent verifies a webhook's signature and decodes it.
	ParseEvent(payload []byte, signature string) (PaymentEvent, error)
}

type Checkout struct {
	OrderID, Title, Currency, SuccessURL, CancelURL string
	Amount, Shipping                                int64
	ExpiresAt                                       time.Time
}

type Transfer struct {
	OrderID, PaymentIntent, Destination, Currency string
	Amount                                        int64
}

// PaymentEvent is a provider notification. Only the fields its Type needs are set.
type PaymentEvent struct {
	ID   string
	Type EventType
	// checkout events. OrderID comes back from the checkout itself (client_reference_id), so a paid
	// checkout finds its order even if saving the checkout's id on the order never happened.
	OrderID, PaymentIntent string
	Paid                   bool
	// account events
	Account        string
	PayoutsEnabled bool
}

type EventType int

const (
	EventOther EventType = iota
	EventCheckoutCompleted
	EventCheckoutExpired
	EventAccountUpdated
	EventRefunded
	EventDisputeOpened
	EventDisputeClosed // the money stays with us
	EventDisputeLost   // the bank gave the buyer the money back
)

func validCategory(c *string) bool { return c == nil || slices.Contains(Categories, *c) }
