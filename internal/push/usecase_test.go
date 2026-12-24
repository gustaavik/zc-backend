package push

import (
	"context"
	"slices"
	"testing"
)

type fakeRepo struct {
	Repository
	subs []Subscription
}

func (r fakeRepo) ForUser(context.Context, string) ([]Subscription, error) { return r.subs, nil }
func (r fakeRepo) Locale(context.Context, string) (string, error)          { return "en", nil }

type fakePresence bool

func (p fakePresence) Online(string) bool { return bool(p) }

type fakeSender struct{ sent []string }

func (s *fakeSender) Send(_ context.Context, sub Subscription, _ Notification) (bool, error) {
	s.sent = append(s.sent, sub.Endpoint)
	return false, nil
}

// A browser tab open on a computer must not silence the phone.
func TestPushReachesPhoneWhileOnline(t *testing.T) {
	const web, phone = "https://web.push.apple.com/QK", "ExponentPushToken[abc]"
	for online, want := range map[bool][]string{true: {phone}, false: {web, phone}} {
		sender := &fakeSender{}
		s := &Service{Repo: fakeRepo{subs: []Subscription{{Endpoint: web}, {Endpoint: phone}}}, Presence: fakePresence(online), Sender: sender}
		s.Push(context.Background(), "u", "message", "Ida", "/messages/1")
		if !slices.Equal(sender.sent, want) {
			t.Errorf("online %v: sent to %v, want %v", online, sender.sent, want)
		}
	}
}

func TestPushService(t *testing.T) {
	for endpoint, want := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/abc":           true,
		"https://updates.push.services.mozilla.com/wpush/x": true,
		"https://web.push.apple.com/QK":                     true,
		"https://wns2-db5p.notify.windows.com/w/?token=x":   true,
		"https://10.43.0.1/api":                             false,
		"https://fcm.googleapis.com.evil.dk/x":              false,
		"https://evilnotify.windows.com/x":                  false,
		"http://fcm.googleapis.com/x":                       false,
		"https://fcm.googleapis.com:8443/x":                 false,
		"https://user@10.0.0.1/x":                           false,
	} {
		if got := pushService(endpoint); got != want {
			t.Errorf("%s: got %v, want %v", endpoint, got, want)
		}
	}
}

func TestIsExpo(t *testing.T) {
	for token, want := range map[string]bool{
		"ExponentPushToken[xxxxxxxxxxxxxxxxxxxxxx]": true,
		"ExponentPushToken[]":                       false,
		"ExponentPushToken[x] ":                     false,
		"https://exp.host/ExponentPushToken[x]":     false,
	} {
		if got := IsExpo(token); got != want {
			t.Errorf("%q: got %v, want %v", token, got, want)
		}
	}
}
