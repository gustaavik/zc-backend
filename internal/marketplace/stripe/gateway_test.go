package stripe

import (
	"fmt"
	"testing"

	stripe "github.com/stripe/stripe-go/v86"
	"github.com/stripe/stripe-go/v86/webhook"

	"zencial/internal/marketplace"
)

func TestParseEvent(t *testing.T) {
	const secret = "whsec_test"
	g := Gateway{WebhookSecret: secret}
	parse := func(typ, object, key string) (marketplace.PaymentEvent, error) {
		p := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Secret: key,
			Payload: fmt.Appendf(nil, `{"id":"evt_1","object":"event","api_version":%q,"type":%q,"data":{"object":%s}}`, stripe.APIVersion, typ, object)})
		return g.ParseEvent(p.Payload, p.Header)
	}
	session := func(status string) string {
		return `{"object":"checkout.session","mode":"payment","client_reference_id":"o1","payment_intent":"pi_1","payment_status":"` + status + `"}`
	}
	dispute := func(status string) string {
		return `{"object":"dispute","payment_intent":"pi_1","status":"` + status + `"}`
	}
	for _, c := range []struct {
		typ, object string
		want        marketplace.PaymentEvent
	}{
		{"checkout.session.completed", session("paid"), marketplace.PaymentEvent{Type: marketplace.EventCheckoutCompleted, OrderID: "o1", PaymentIntent: "pi_1", Paid: true}},
		{"checkout.session.completed", session("unpaid"), marketplace.PaymentEvent{Type: marketplace.EventCheckoutCompleted, OrderID: "o1", PaymentIntent: "pi_1"}},
		{"checkout.session.async_payment_succeeded", session("paid"), marketplace.PaymentEvent{Type: marketplace.EventCheckoutCompleted, OrderID: "o1", PaymentIntent: "pi_1", Paid: true}},
		{"checkout.session.async_payment_failed", session("unpaid"), marketplace.PaymentEvent{Type: marketplace.EventCheckoutExpired, OrderID: "o1", PaymentIntent: "pi_1"}},
		{"checkout.session.expired", session("unpaid"), marketplace.PaymentEvent{Type: marketplace.EventCheckoutExpired, OrderID: "o1", PaymentIntent: "pi_1"}},
		{"checkout.session.completed", `{"object":"checkout.session","mode":"subscription"}`, marketplace.PaymentEvent{}},
		{"account.updated", `{"object":"account","id":"acct_1","payouts_enabled":true}`, marketplace.PaymentEvent{Type: marketplace.EventAccountUpdated, Account: "acct_1", PayoutsEnabled: true}},
		{"charge.refunded", `{"object":"charge","payment_intent":"pi_1","refunded":true}`, marketplace.PaymentEvent{Type: marketplace.EventRefunded, PaymentIntent: "pi_1"}},
		{"charge.refunded", `{"object":"charge","payment_intent":"pi_1","refunded":false}`, marketplace.PaymentEvent{}}, // only part of it
		{"charge.dispute.created", dispute("needs_response"), marketplace.PaymentEvent{Type: marketplace.EventDisputeOpened, PaymentIntent: "pi_1"}},
		{"charge.dispute.closed", dispute("won"), marketplace.PaymentEvent{Type: marketplace.EventDisputeClosed, PaymentIntent: "pi_1"}},
		{"charge.dispute.closed", dispute("warning_closed"), marketplace.PaymentEvent{Type: marketplace.EventDisputeClosed, PaymentIntent: "pi_1"}},
		{"charge.dispute.closed", dispute("lost"), marketplace.PaymentEvent{Type: marketplace.EventDisputeLost, PaymentIntent: "pi_1"}},
	} {
		c.want.ID = "evt_1"
		if got, err := parse(c.typ, c.object, secret); err != nil || got != c.want {
			t.Errorf("%s %s: got %+v, %v", c.typ, c.object, got, err)
		}
	}
	if _, err := parse("charge.refunded", `{"object":"charge"}`, "whsec_other"); err == nil {
		t.Error("accepted someone else's signature")
	}
}
