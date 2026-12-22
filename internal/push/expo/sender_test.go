package expo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"zencial/internal/push"
)

func TestSend(t *testing.T) {
	var got map[string]any
	reply := `{"data":{"status":"ok","id":"x"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(reply))
	}))
	defer srv.Close()
	s := Sender{URL: srv.URL}
	sub := push.Subscription{Endpoint: "ExponentPushToken[abc]"}

	gone, err := s.Send(context.Background(), sub, push.Notification{Title: "Zencial", Body: "hi", URL: "/p/1"})
	if err != nil || gone || got["to"] != "ExponentPushToken[abc]" || got["data"].(map[string]any)["url"] != "/p/1" {
		t.Fatalf("ok: gone %v, err %v, body %v", gone, err, got)
	}
	reply = `{"data":{"status":"error","message":"gone","details":{"error":"DeviceNotRegistered"}}}`
	if gone, err := s.Send(context.Background(), sub, push.Notification{}); !gone || err != nil {
		t.Errorf("unregistered: gone %v, err %v", gone, err)
	}
	reply = `{"data":{"status":"error","message":"too big","details":{"error":"MessageTooBig"}}}`
	if gone, err := s.Send(context.Background(), sub, push.Notification{}); gone || err == nil {
		t.Errorf("other error: gone %v, err %v", gone, err)
	}
}
