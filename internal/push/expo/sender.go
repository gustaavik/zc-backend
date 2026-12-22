// Package expo implements push.Sender for the native app through Expo's push service (APNs and FCM behind it).
package expo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"zencial/internal/push"
)

type Sender struct {
	URL    string // "" means Expo's production endpoint
	Client *http.Client
}

var _ push.Sender = Sender{}

func (s Sender) Send(ctx context.Context, sub push.Subscription, n push.Notification) (bool, error) {
	url := s.URL
	if url == "" {
		url = "https://exp.host/--/api/v2/push/send"
	}
	client := s.Client
	if client == nil {
		client = http.DefaultClient
	}
	body, _ := json.Marshal(map[string]any{
		"to": sub.Endpoint, "title": n.Title, "body": n.Body, "data": map[string]string{"url": n.URL}, "sound": "default",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	var out struct {
		Data struct {
			Status, Message string
			Details         struct{ Error string }
		}
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode >= 300 {
		return false, fmt.Errorf("expo push: status %d: %v", res.StatusCode, err)
	}
	if out.Data.Status == "error" {
		if out.Data.Details.Error == "DeviceNotRegistered" {
			return true, nil
		}
		return false, fmt.Errorf("expo push: %s", out.Data.Message)
	}
	return false, nil
}

// Router sends Expo tokens through Expo and everything else through Web.
type Router struct {
	Expo, Web push.Sender
}

func (r Router) Send(ctx context.Context, sub push.Subscription, n push.Notification) (bool, error) {
	if push.IsExpo(sub.Endpoint) {
		return r.Expo.Send(ctx, sub, n)
	}
	return r.Web.Send(ctx, sub, n)
}
