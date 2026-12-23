package stripe

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	stripe "github.com/stripe/stripe-go/v86"
	"github.com/stripe/stripe-go/v86/webhook"

	"zencial/internal/membership"
)

// fake answers like Stripe and records what was asked.
func fake(t *testing.T, answers map[string]string) (Gateway, *[]string) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		call := r.Method + " " + r.URL.Path
		calls = append(calls, call+" "+r.PostForm.Encode())
		body, ok := answers[call]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"error":{"type":"invalid_request_error","code":"resource_missing","message":"no such thing"}}`
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	cfg := &stripe.BackendConfig{URL: stripe.String(srv.URL), MaxNetworkRetries: stripe.Int64(0)}
	return Gateway{WebhookSecret: "whsec_test",
		Client: stripe.NewClient("sk_test_x", stripe.WithBackends(stripe.NewBackendsWithConfig(cfg)))}, &calls
}

func list(items string) string { return `{"object":"list","has_more":false,"data":[` + items + `]}` }

func TestSubscriptionPicksTheLiveOne(t *testing.T) {
	g, _ := fake(t, map[string]string{"GET /v1/subscriptions": list(`
		{"id":"sub_3","status":"incomplete"},
		{"id":"sub_2","status":"canceled"},
		{"id":"sub_1","status":"active","start_date":1000,"cancel_at":5000,
			"items":{"data":[{"current_period_end":5000,"price":{"recurring":{"interval":"year"}}}]}}`)})
	got, err := g.Subscription(context.Background(), "cus_1")
	want := membership.Subscription{ID: "sub_1", Status: "active", Interval: "year", StartedAt: time.Unix(1000, 0), PeriodEnd: time.Unix(5000, 0), Cancels: true}
	if err != nil || got != want {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestWithdrawRefundsThenCancels(t *testing.T) {
	g, calls := fake(t, map[string]string{
		"GET /v1/charges":                list(`{"id":"ch_1","paid":true},{"id":"ch_2","paid":true,"refunded":true},{"id":"ch_3","paid":false}`),
		"POST /v1/refunds":               `{"id":"re_1"}`,
		"GET /v1/subscriptions":          list(`{"id":"sub_1","status":"active"}`),
		"DELETE /v1/subscriptions/sub_1": `{"id":"sub_1","status":"canceled"}`,
	})
	if err := g.Withdraw(context.Background(), "cus_1", time.Unix(1000, 0)); err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /v1/charges ", "POST /v1/refunds charge=ch_1", "GET /v1/subscriptions ", "DELETE /v1/subscriptions/sub_1 "}
	if !slices.Equal(*calls, want) {
		t.Fatalf("calls %q", *calls)
	}
}

func TestCheckoutClosesEarlierOnes(t *testing.T) {
	g, calls := fake(t, map[string]string{
		"GET /v1/checkout/sessions":                list(`{"id":"cs_old"}`),
		"POST /v1/checkout/sessions/cs_old/expire": `{"id":"cs_old"}`,
		"POST /v1/checkout/sessions":               `{"id":"cs_new","url":"https://pay"}`,
	})
	url, err := g.Checkout(context.Background(), membership.Checkout{Customer: "cus_1", Interval: "month", Locale: "da", Amount: 2900})
	if err != nil || url != "https://pay" || len(*calls) != 3 {
		t.Fatalf("url %q, err %v, calls %q", url, err, *calls)
	}
}

func TestDeleteCustomerTwice(t *testing.T) {
	g, _ := fake(t, nil)
	if err := g.DeleteCustomer(context.Background(), "cus_gone"); err != nil {
		t.Fatal(err)
	}
}

func TestParseEvent(t *testing.T) {
	g, _ := fake(t, nil)
	for object, want := range map[string]string{
		`{"id":"sub_1","object":"subscription","customer":"cus_1"}`: "cus_1",
		`{"id":"cs_1","object":"checkout.session","customer":null}`: "",
	} {
		p := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Secret: "whsec_test", Payload: fmt.Appendf(nil,
			`{"id":"evt_1","object":"event","type":"x","api_version":"%s","data":{"object":%s}}`, stripe.APIVersion, object)})
		if got, err := g.ParseEvent(p.Payload, p.Header); err != nil || got != want {
			t.Errorf("%s: got %q, err %v", object, got, err)
		}
		if _, err := g.ParseEvent(p.Payload, "t=1,v1=bad"); err == nil {
			t.Error("forged event accepted")
		}
	}
}
