// Package postgres implements gdpr.Repository.
package postgres

import (
	"context"
	"maps"
	"slices"
	"time"

	"zencial/internal/core"
	"zencial/internal/gdpr"
	"zencial/internal/platform/pg"
)

type Repo struct{ pg.DB } // embedded for IsAdmin

var _ gdpr.Repository = Repo{}

// documents: each is one query returning JSON for user $1.
var documents = map[string]string{
	"profile.json": `select row_to_json(x) from (select id, email, handle, display_name, bio, location, locale, created_at, verified_at, email_verified_at, invite_id,
		posts_visibility, friends_visibility, location_visibility, requests_from, stripe_account_id, stripe_payouts_enabled, supporter_until, show_supporter, access_revoked_at, access_revoked_until
		from users where id = $1) x`,
	"posts.json":         `select coalesce(json_agg(x order by x.created_at), '[]') from (select id, target_type, target_id, body, shared_post_id, music_title, music_artist, created_at, edited_at, (select l.options from polls l where l.post_id = posts.id) as poll_options from posts where author_id = $1 and deleted_at is null) x`,
	"comments.json":      `select coalesce(json_agg(x order by x.created_at), '[]') from (select id, post_id, parent_id, body, created_at from comments where author_id = $1) x`,
	"reactions.json":     `select coalesce(json_agg(x), '[]') from (select subject_type, subject_id, kind, created_at from reactions where user_id = $1) x`,
	"poll_votes.json":    `select coalesce(json_agg(x order by x.created_at), '[]') from (select v.post_id, l.options[v.choice + 1] as choice, v.created_at from poll_votes v join polls l on l.post_id = v.post_id where v.user_id = $1) x`,
	"friends.json":       `select coalesce(json_agg(x), '[]') from (select u.handle, u.display_name, f.status, f.created_at from friendships f join users u on u.id = case when f.requester_id = $1 then f.addressee_id else f.requester_id end where $1 in (f.requester_id, f.addressee_id)) x`,
	"communities.json":   `select coalesce(json_agg(x), '[]') from (select c.slug, c.name, m.role, m.status, m.created_at from community_members m join communities c on c.id = m.community_id where m.user_id = $1) x`,
	"events.json":        `select coalesce(json_agg(x), '[]') from (select e.id, e.title, e.starts_at, e.visibility, r.status, e.host_id = $1 as host from event_rsvps r join events e on e.id = r.event_id where r.user_id = $1) x`,
	"hosted_events.json": `select coalesce(json_agg(x), '[]') from (select id, title, description, location, starts_at, ends_at, visibility, community_id, created_at from events where host_id = $1) x`,
	"logins.json":        `select coalesce(json_agg(x), '[]') from (select provider, subject, created_at from oauth_identities where user_id = $1) x`,
	"sessions.json":      `select coalesce(json_agg(x), '[]') from (select created_at, expires_at from sessions where user_id = $1) x`,
	"push.json":          `select coalesce(json_agg(x), '[]') from (select endpoint, created_at from push_subscriptions where user_id = $1) x`,
	"reports.json":       `select coalesce(json_agg(x), '[]') from (select subject_type, subject_id, reason, status, created_at from reports where reporter_id = $1) x`,
	"event_invites.json": `select coalesce(json_agg(x), '[]') from (select e.id, e.title, e.starts_at, i.created_at as invited_at from event_invites i join events e on e.id = i.event_id where i.user_id = $1) x`,
	"listings.json":      `select coalesce(json_agg(x), '[]') from (select id, title, description, price_minor, currency, category, condition, location, status, parcel_size, created_at from listings where seller_id = $1) x`,
	"orders.json": `select coalesce(json_agg(x), '[]') from (select o.id, o.title, o.amount_minor, o.shipping_minor, o.currency, o.status, o.created_at,
		exists (select 1 from order_disputes d where d.order_id = o.id) as disputed, case when o.buyer_id = $1 then 'buyer' else 'seller' end as role,
		(select json_agg(json_build_object('status', e.status, 'at', e.created_at) order by e.id) from order_events e where e.order_id = o.id) as history
		from order_state o where $1 in (o.buyer_id, o.seller_id)) x`,
	"community_invites.json": `select coalesce(json_agg(x), '[]') from (select c.slug, c.name, i.invited_by = $1 as sent, i.created_at as invited_at from community_invites i join communities c on c.id = i.community_id where $1 in (i.user_id, i.invited_by)) x`,
	"address.json":           `select coalesce(json_agg(x), '[]') from (select name, line1, line2, postal_code, city, country, phone, updated_at from addresses where user_id = $1) x`,
	"order_addresses.json":   `select coalesce(json_agg(x), '[]') from (select order_id, role, name, line1, line2, postal_code, city, country, phone from order_addresses where user_id = $1) x`,
	"membership.json":        `select coalesce(json_agg(x), '[]') from (select customer_id, subscription_id, status, billing, started_at, period_end, cancels, created_at from memberships where user_id = $1) x`,
	"messages.json":          `select coalesce(json_agg(x order by x.created_at), '[]') from (select m.conversation_id, m.body, encode(m.ciphertext, 'base64') as ciphertext, m.media_id, m.created_at from messages m where m.sender_id = $1) x`,
	"message_reactions.json": `select coalesce(json_agg(x order by x.created_at), '[]') from (select r.message_id, m.conversation_id, r.emoji, encode(r.ciphertext, 'base64') as ciphertext, r.created_at from message_reactions r join messages m on m.id = r.message_id where r.user_id = $1) x`,
	"e2e_key.json":           `select coalesce(json_agg(x), '[]') from (select encode(public_key, 'base64') as public_key, encode(sealed_key, 'base64') as sealed_key, encode(salt, 'base64') as salt, updated_at from e2e_keys where user_id = $1) x`,
	"activity.json":          `select coalesce(json_agg(x order by x.day), '[]') from (select day, minutes from user_activity where user_id = $1) x`,
	"sanctions.json":         `select coalesce(json_agg(x order by x.created_at), '[]') from (select kind, reason, note, until, created_at from sanctions where user_id = $1) x`,
	"blocks.json":            `select coalesce(json_agg(x), '[]') from (select u.handle, b.created_at from blocks b join users u on u.id = b.blocked_id where b.blocker_id = $1) x`,
	"notifications.json":     `select coalesce(json_agg(x), '[]') from (select kind, subject_type, subject_id, created_at, read_at from notifications where user_id = $1) x`,
}

func (r Repo) Documents() []string { return slices.Sorted(maps.Keys(documents)) }

func (r Repo) Document(ctx context.Context, name, user string) (b []byte, err error) {
	err = r.DB.QueryRow(ctx, documents[name], user).Scan(&b)
	return
}

func (r Repo) Media(ctx context.Context, user string) ([]gdpr.StoredMedia, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (m gdpr.StoredMedia, err error) {
		return m, row.Scan(&m.ID, &m.Key, &m.Mime)
	}, `select id, coalesce(out_key, key), mime from media where owner_id = $1 and status = 'ready'`, user)
}

// openOrder is true when user (a column or param) is in the middle of buying or selling something.
func openOrder(user string) string {
	return `exists (select 1 from order_state where ` + user + ` in (buyer_id, seller_id) and status in ('pending', 'paid', 'shipped'))`
}

func (r Repo) Account(ctx context.Context, user string) (a gdpr.Account, err error) {
	err = r.DB.QueryRow(ctx, `select handle, email::text, locale, `+openOrder("$1")+`, deletion_requested_at is not null
		from users where id = $1`, user).Scan(&a.Handle, &a.Email, &a.Locale, &a.OpenOrders, &a.Waiting)
	return
}

func (r Repo) RequestDeletion(ctx context.Context, user string) error {
	return r.DB.Tx(ctx, func(tx pg.DB) error {
		if _, err := tx.Exec(ctx, `update users set deletion_requested_at = now(), supporter_until = null where id = $1`, user); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `delete from sessions where user_id = $1`, user); err != nil {
			return err
		}
		// The Stripe customer is gone, so if they come back a new membership needs a new one.
		if _, err := tx.Exec(ctx, `delete from memberships where user_id = $1`, user); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `delete from community_members where user_id = $1 and role = 'member'
			and community_id = (select id from communities where slug = $2)`, user, core.SupporterCommunity)
		return err
	})
}

func (r Repo) Waiting(ctx context.Context) ([]gdpr.Waiting, error) {
	return pg.List(ctx, r.DB, func(row pg.Row) (w gdpr.Waiting, err error) {
		// The real name last, over the one UserCols may hide.
		return w, row.Scan(append(pg.UserDest(&w.User), &w.Email, &w.RequestedAt, &w.User.Handle, &w.User.DisplayName)...)
	}, `select `+pg.UserCols("u")+`, u.email::text, u.deletion_requested_at, u.handle, u.display_name
		from users u where u.deletion_requested_at is not null order by u.deletion_requested_at`)
}

// Purge is one statement, so a login at the same moment either cancels in time or finds no account.
func (r Repo) Purge(ctx context.Context, before time.Time) (int64, error) {
	return r.DB.Exec(ctx, `delete from users where deletion_requested_at < $1 and not `+openOrder("users.id"), before)
}

func (r Repo) BlobKeys(ctx context.Context, user string) ([]string, error) {
	return pg.Strings(ctx, r.DB, `select k from media, unnest(array[key, out_key, poster_key]) k
		where owner_id = $1 and k is not null`, user)
}

func (r Repo) DeleteUser(ctx context.Context, user string) error {
	_, err := r.DB.Exec(ctx, `delete from users where id = $1`, user)
	return err
}
