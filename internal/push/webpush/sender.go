// Package webpush implements push.Sender with VAPID-signed Web Push.
package webpush

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	webpush "github.com/SherClockHolmes/webpush-go"

	"zencial/internal/push"
)

type Sender struct {
	PublicKey, PrivateKey string
	Subscriber            string // mailto: or https: contact for push services
}

var _ push.Sender = Sender{}

func (s Sender) Send(ctx context.Context, sub push.Subscription, n push.Notification) (bool, error) {
	payload, _ := json.Marshal(map[string]string{"title": n.Title, "body": n.Body, "url": n.URL})
	ws := &webpush.Subscription{Endpoint: sub.Endpoint, Keys: webpush.Keys{P256dh: sub.P256dh, Auth: sub.Auth}}
	res, err := webpush.SendNotificationWithContext(ctx, payload, ws, &webpush.Options{
		Subscriber: s.Subscriber, VAPIDPublicKey: s.PublicKey, VAPIDPrivateKey: s.PrivateKey, TTL: 86400, Urgency: webpush.UrgencyNormal,
	})
	if err != nil {
		return false, err
	}
	res.Body.Close()
	if res.StatusCode == http.StatusGone || res.StatusCode == http.StatusNotFound {
		return true, nil
	}
	if res.StatusCode >= 300 {
		return false, fmt.Errorf("web push: status %d", res.StatusCode)
	}
	return false, nil
}

// GenerateKeys returns a new VAPID key pair (public, private).
func GenerateKeys() (string, string, error) {
	priv, pub, err := webpush.GenerateVAPIDKeys()
	return pub, priv, err
}

// Keys returns the configured key pair, or throwaway keys for local development.
func Keys(pub, priv string) (string, string) {
	if pub != "" && priv != "" {
		return pub, priv
	}
	pub, priv, err := GenerateKeys()
	if err != nil {
		panic(err)
	}
	slog.Warn("VAPID keys not set; generated temporary ones (push subscriptions break on restart)")
	return pub, priv
}
