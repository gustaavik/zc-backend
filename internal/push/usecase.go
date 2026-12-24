package push

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"

	"zencial/internal/core"
)

type Service struct {
	Repo      Repository
	Presence  Presence
	Sender    Sender
	PublicKey string // VAPID key browsers subscribe with
}

func (s *Service) Subscribe(ctx context.Context, user string, sub Subscription) error {
	web := pushService(sub.Endpoint) && sub.P256dh != "" && sub.Auth != "" && len(sub.Endpoint) <= 2000
	if !web && !IsExpo(sub.Endpoint) {
		return core.Invalid("invalid")
	}
	return s.Repo.Save(ctx, user, sub)
}

// pushHosts are the browsers' push services. We POST to the endpoint on every notification,
// so any other host would let a user aim those requests into our own network.
var pushHosts = []string{"fcm.googleapis.com", "updates.push.services.mozilla.com", "web.push.apple.com", ".notify.windows.com"}

func pushService(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Port() != "" {
		return false
	}
	for _, h := range pushHosts {
		if u.Hostname() == h || (strings.HasPrefix(h, ".") && strings.HasSuffix(u.Hostname(), h)) {
			return true
		}
	}
	return false
}

var expoToken = regexp.MustCompile(`^ExponentPushToken\[[A-Za-z0-9_-]{1,100}\]$`)

// IsExpo says the endpoint is the native app's Expo push token rather than a browser's Web Push endpoint.
// The app stores it in the endpoint column, without keys.
func IsExpo(endpoint string) bool { return expoToken.MatchString(endpoint) }

func (s *Service) Unsubscribe(ctx context.Context, user, endpoint string) error {
	return s.Repo.Delete(ctx, user, endpoint)
}

var texts = map[string]map[string]string{
	"da": {"comment": "%s kommenterede dit opslag", "reply": "%s svarede på din kommentar", "mention": "%s nævnte dig i en kommentar", "reaction": "%s reagerede på dit opslag",
		"share": "%s delte dit opslag", "friend_request": "%s vil gerne være venner", "friend_accept": "%s accepterede din venneanmodning",
		"message": "Ny besked fra %s", "order": "Nyt i en handel med %s",
		"event_invite": "%s inviterede dig til et arrangement", "community_invite": "%s inviterede dig til et fællesskab", "poll": "%s startede en afstemning",
		"poll_ending": "Sidste chance for at stemme i afstemningen fra %s", "poll_result": "Afstemningen er slut. Flest stemmer: %s"},
	"en": {"comment": "%s commented on your post", "reply": "%s replied to your comment", "mention": "%s mentioned you in a comment", "reaction": "%s reacted to your post",
		"share": "%s shared your post", "friend_request": "%s sent you a friend request", "friend_accept": "%s accepted your friend request",
		"message": "New message from %s", "order": "Update on a sale with %s",
		"event_invite": "%s invited you to an event", "community_invite": "%s invited you to a community", "poll": "%s started a poll",
		"poll_ending": "Last chance to vote in the poll from %s", "poll_result": "The poll has ended. Most votes: %s"},
}

// Push sends to the user's phones, and to their browsers when they are offline, in their language.
// Phones always get it: a tab open on a computer says nothing about the phone, and the app mutes itself while open.
// Expired subscriptions are removed.
func (s *Service) Push(ctx context.Context, userID, kind, actorName, url string) {
	online := s.Presence != nil && s.Presence.Online(userID)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	locale, err := s.Repo.Locale(ctx, userID)
	if err != nil {
		return
	}
	format, ok := texts[locale][kind]
	if !ok {
		return
	}
	n := Notification{Title: "Zencial", Body: fmt.Sprintf(format, actorName), URL: url}
	subs, err := s.Repo.ForUser(ctx, userID)
	if err != nil {
		return
	}
	for _, sub := range subs {
		if online && !IsExpo(sub.Endpoint) {
			continue
		}
		gone, err := s.Sender.Send(ctx, sub, n)
		if err != nil {
			slog.Warn("push failed", "err", err)
			continue
		}
		if gone {
			s.Repo.Forget(ctx, sub.Endpoint)
		}
	}
}
