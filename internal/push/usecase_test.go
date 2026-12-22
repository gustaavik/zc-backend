package push

import "testing"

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
