// Package push sends Web Push notifications (VAPID) to users who are not online.
package push

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	"zencial/internal/httpx"
)

type Presence interface {
	Online(userID string) bool
}

type Service struct {
	DB                 *pgxpool.Pool
	Presence           Presence
	PublicKey, Private string
	Subscriber         string // mailto: or https: contact for push services
}

// Keys returns configured VAPID keys, generating throwaway ones for local dev.
func Keys(pub, priv string) (string, string) {
	if pub != "" && priv != "" {
		return pub, priv
	}
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		panic(err)
	}
	slog.Warn("VAPID keys not set; generated temporary ones (push subscriptions break on restart)")
	return pub, priv
}

func (s *Service) Routes(r chi.Router) {
	r.Get("/push/key", func(w http.ResponseWriter, r *http.Request) {
		httpx.JSON(w, 200, map[string]string{"key": s.PublicKey})
	})
	r.Post("/push/subscribe", httpx.Handler(s.subscribe).ServeHTTP)
	r.Post("/push/unsubscribe", httpx.Handler(s.unsubscribe).ServeHTTP)
}

type subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

func (s *Service) subscribe(w http.ResponseWriter, r *http.Request) error {
	var in subscription
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if in.Endpoint == "" || in.Keys.P256dh == "" || in.Keys.Auth == "" || len(in.Endpoint) > 2000 {
		return httpx.Invalid("invalid")
	}
	_, err := s.DB.Exec(r.Context(), `insert into push_subscriptions (endpoint, user_id, p256dh, auth) values ($1, $2, $3, $4)
		on conflict (endpoint) do update set user_id = excluded.user_id, p256dh = excluded.p256dh, auth = excluded.auth`,
		in.Endpoint, auth.UserID(r.Context()), in.Keys.P256dh, in.Keys.Auth)
	if err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

func (s *Service) unsubscribe(w http.ResponseWriter, r *http.Request) error {
	var in subscription
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	if _, err := s.DB.Exec(r.Context(), `delete from push_subscriptions where endpoint = $1 and user_id = $2`, in.Endpoint, auth.UserID(r.Context())); err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

var texts = map[string]map[string]string{
	"da": {"comment": "%s kommenterede dit opslag", "reply": "%s svarede på din kommentar", "reaction": "%s reagerede på dit opslag",
		"share": "%s delte dit opslag", "friend_request": "%s vil gerne være venner", "friend_accept": "%s accepterede din venneanmodning",
		"message": "Ny besked fra %s", "order": "Nyt i en handel med %s"},
	"en": {"comment": "%s commented on your post", "reply": "%s replied to your comment", "reaction": "%s reacted to your post",
		"share": "%s shared your post", "friend_request": "%s sent you a friend request", "friend_accept": "%s accepted your friend request",
		"message": "New message from %s", "order": "Update on a sale with %s"},
}

// Push sends to every device of an offline user. Expired subscriptions are removed.
func (s *Service) Push(ctx context.Context, userID, kind, actorName, url string) {
	if s.Presence != nil && s.Presence.Online(userID) {
		return
	}
	var locale string
	if err := s.DB.QueryRow(ctx, `select locale from users where id = $1`, userID).Scan(&locale); err != nil {
		return
	}
	format, ok := texts[locale][kind]
	if !ok {
		return
	}
	payload, _ := json.Marshal(map[string]string{"title": "Zencial", "body": fmt.Sprintf(format, actorName), "url": url})

	rows, err := s.DB.Query(ctx, `select endpoint, p256dh, auth from push_subscriptions where user_id = $1`, userID)
	if err != nil {
		return
	}
	subs, _ := pgx.CollectRows(rows, func(row pgx.CollectableRow) (webpush.Subscription, error) {
		var sub webpush.Subscription
		err := row.Scan(&sub.Endpoint, &sub.Keys.P256dh, &sub.Keys.Auth)
		return sub, err
	})
	for _, sub := range subs {
		res, err := webpush.SendNotificationWithContext(ctx, payload, &sub, &webpush.Options{
			Subscriber: s.Subscriber, VAPIDPublicKey: s.PublicKey, VAPIDPrivateKey: s.Private, TTL: 86400, Urgency: webpush.UrgencyNormal,
		})
		if err != nil {
			slog.Warn("push failed", "err", err)
			continue
		}
		res.Body.Close()
		if res.StatusCode == http.StatusGone || res.StatusCode == http.StatusNotFound {
			s.DB.Exec(ctx, `delete from push_subscriptions where endpoint = $1`, sub.Endpoint)
		}
	}
}
