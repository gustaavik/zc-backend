// Package postgres implements messages.Repository.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"zencial/internal/core"
	"zencial/internal/messages"
	"zencial/internal/platform/pg"
)

type Repo struct{ DB pg.DB }

var _ messages.Repository = Repo{}

const selectConversation = `select c.id, c.last_message_at,
	x.body, x.sender_id, x.created_at, x.media_id is not null, x.ciphertext, decode(x.keys->>$1::text, 'base64'),
	(select count(*) from messages y where y.conversation_id = c.id and y.sender_id <> $1 and y.created_at > me.last_read_at)
	from conversations c join conversation_members me on me.conversation_id = c.id and me.user_id = $1
	left join lateral (select body, sender_id, created_at, media_id, ciphertext, keys from messages x
		where x.conversation_id = c.id order by x.id desc limit 1) x on true`

func (r Repo) conversations(ctx context.Context, viewer, sql string, args ...any) ([]messages.Conversation, error) {
	cs, err := pg.List(ctx, r.DB, func(row pg.Row) (c messages.Conversation, err error) {
		var body, sender *string
		var at *time.Time
		var media *bool
		var sealed messages.Sealed
		if err = row.Scan(&c.ID, &c.LastMessageAt, &body, &sender, &at, &media, &sealed.Ciphertext, &sealed.Key, &c.Unread); err == nil && body != nil {
			c.Last = &messages.Preview{Body: *body, SenderID: *sender, CreatedAt: *at, HasMedia: *media, Sealed: sealed}
		}
		return
	}, sql, args...)
	if err != nil || len(cs) == 0 {
		return cs, err
	}
	ids := make([]string, len(cs))
	for i, c := range cs {
		ids[i] = c.ID
	}
	type member struct {
		conv string
		u    core.UserRef
	}
	ms, err := pg.List(ctx, r.DB, func(row pg.Row) (m member, err error) {
		return m, row.Scan(append([]any{&m.conv}, pg.UserDest(&m.u)...)...)
	}, `select m.conversation_id, `+pg.UserCols("u")+` from conversation_members m join users u on u.id = m.user_id
		where m.conversation_id = any($1::uuid[]) and m.user_id <> $2`, ids, viewer)
	byConv := map[string][]core.UserRef{}
	for _, m := range ms {
		byConv[m.conv] = append(byConv[m.conv], m.u)
	}
	for i := range cs {
		cs[i].Members = byConv[cs[i].ID]
	}
	return cs, err
}

func (r Repo) List(ctx context.Context, viewer string) ([]messages.Conversation, error) {
	return r.conversations(ctx, viewer, selectConversation+` order by c.last_message_at desc limit 100`, viewer)
}

func (r Repo) Get(ctx context.Context, viewer, id string) (messages.Conversation, error) {
	cs, err := r.conversations(ctx, viewer, selectConversation+` where c.id = $2`, viewer, id)
	if err != nil {
		return messages.Conversation{}, err
	}
	if len(cs) == 0 {
		return messages.Conversation{}, core.ErrNotFound
	}
	return cs[0], nil
}

func (r Repo) Open(ctx context.Context, members []string) (id string, err error) {
	err = r.DB.Tx(ctx, func(tx pg.DB) error {
		// Serialise opens for the same member set so two tabs don't create twins.
		if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtext(array_to_string($1::uuid[], ',')))`, members); err != nil {
			return err
		}
		// Only conversations of one member (index conversation_members_user), not the whole table.
		err := tx.QueryRow(ctx, `select conversation_id from conversation_members
			where conversation_id in (select conversation_id from conversation_members where user_id = $2)
			group by conversation_id having array_agg(user_id order by user_id) = $1::uuid[]`, members, members[0]).Scan(&id)
		if !errors.Is(err, core.ErrNotFound) {
			return err
		}
		if err := tx.QueryRow(ctx, `insert into conversations default values returning id`).Scan(&id); err != nil {
			return err
		}
		n, err := tx.Exec(ctx, `insert into conversation_members (conversation_id, user_id)
			select $1, u.id from users u where u.id = any($2::uuid[])`, id, members)
		if err == nil && int(n) != len(members) {
			return core.Invalid("members_invalid")
		}
		return err
	})
	return
}

func (r Repo) IsMember(ctx context.Context, convID, user string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select exists (select 1 from conversation_members where conversation_id = $1 and user_id = $2)`,
		convID, user).Scan(&ok)
	return
}

// selectMessage takes the reader's id as $1 (null for none) to pick out their wrapped key.
var selectMessage = `select x.id, x.conversation_id, x.body, x.created_at, x.ciphertext, decode(x.keys->>$1::text, 'base64'), ` + pg.UserCols("u") + `,
	m.id, m.kind, m.status, m.width, m.height
	from messages x join users u on u.id = x.sender_id left join media m on m.id = x.media_id`

func scanMessage(row pg.Row) (x messages.Message, err error) {
	var mid, kind, status *string
	var w, h *int
	dest := append([]any{&x.ID, &x.ConversationID, &x.Body, &x.CreatedAt, &x.Ciphertext, &x.Key}, pg.UserDest(&x.Sender)...)
	if err = row.Scan(append(dest, &mid, &kind, &status, &w, &h)...); err == nil && mid != nil {
		x.Media = &core.MediaRef{ID: *mid, Kind: *kind, Status: *status, Width: w, Height: h}
	}
	return
}

func (r Repo) Messages(ctx context.Context, viewer, convID string, p core.Page) ([]messages.Message, error) {
	ms, err := pg.List(ctx, r.DB, scanMessage, selectMessage+` where x.conversation_id = $2 and ($3::uuid is null or x.id < $3)
		order by x.id desc limit $4`, viewer, convID, p.Before, p.Limit)
	if err != nil || len(ms) == 0 {
		return ms, err
	}
	ids := make([]string, len(ms))
	at := make(map[string]int, len(ms))
	for i, m := range ms {
		ids[i], at[m.ID] = m.ID, i
	}
	type row struct {
		msg string
		messages.Reaction
	}
	rs, err := pg.List(ctx, r.DB, func(rw pg.Row) (x row, err error) {
		var emoji *string
		err = rw.Scan(&x.msg, &x.UserID, &emoji, &x.Ciphertext)
		if emoji != nil {
			x.Emoji = *emoji
		}
		return
	}, `select message_id, user_id, emoji, ciphertext from message_reactions where message_id = any($1::uuid[]) order by created_at`, ids)
	for _, x := range rs {
		ms[at[x.msg]].Reactions = append(ms[at[x.msg]].Reactions, x.Reaction)
	}
	return ms, err
}

func (r Repo) SetReaction(ctx context.Context, messageID string, x messages.Reaction) error {
	_, err := r.DB.Exec(ctx, `insert into message_reactions (message_id, user_id, emoji, ciphertext) values ($1, $2, nullif($3, ''), $4)
		on conflict (message_id, user_id) do update set emoji = excluded.emoji, ciphertext = excluded.ciphertext, created_at = now()`,
		messageID, x.UserID, x.Emoji, x.Ciphertext)
	return err
}

func (r Repo) DeleteReaction(ctx context.Context, messageID, user string) error {
	_, err := r.DB.Exec(ctx, `delete from message_reactions where message_id = $1 and user_id = $2`, messageID, user)
	return err
}

func (r Repo) Send(ctx context.Context, convID, sender string, out messages.Outgoing) (id string, err error) {
	var keys *string // jsonb; byte slices encode as base64
	if out.Keys != nil {
		b, err := json.Marshal(out.Keys)
		if err != nil {
			return "", err
		}
		keys = new(string(b))
	}
	err = r.DB.QueryRow(ctx, `with m as (insert into messages (conversation_id, sender_id, body, media_id, ciphertext, keys)
			values ($1, $2, $3, (select id from media where id = $4::uuid and owner_id = $2), $5, $6::jsonb) returning id, created_at),
		c as (update conversations set last_message_at = (select created_at from m) where id = $1)
		select id from m`, convID, sender, out.Body, out.MediaID, out.Ciphertext, keys).Scan(&id)
	return
}

func (r Repo) Message(ctx context.Context, id string) (messages.Message, error) {
	return scanMessage(r.DB.QueryRow(ctx, selectMessage+` where x.id = $2`, nil, id))
}

func (r Repo) AnyBlocked(ctx context.Context, user string, others []string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select exists (select 1 from unnest($2::uuid[]) o where `+pg.Blocked("o", "$1")+`)`, user, others).Scan(&ok)
	return
}

func (r Repo) MemberIDs(ctx context.Context, convID string) ([]string, error) {
	return pg.Strings(ctx, r.DB, `select user_id from conversation_members where conversation_id = $1`, convID)
}

func (r Repo) DisplayName(ctx context.Context, user string) (name string, err error) {
	err = r.DB.QueryRow(ctx, `select display_name from users where id = $1`, user).Scan(&name)
	return
}

func (r Repo) MarkRead(ctx context.Context, convID, user string) error {
	_, err := r.DB.Exec(ctx, `update conversation_members set last_read_at = now() where conversation_id = $1 and user_id = $2`, convID, user)
	return err
}

func (r Repo) KeyPair(ctx context.Context, user string) (k messages.KeyPair, err error) {
	err = r.DB.QueryRow(ctx, `select public_key, sealed_key, salt from e2e_keys where user_id = $1`, user).
		Scan(&k.PublicKey, &k.SealedKey, &k.Salt)
	return
}

func (r Repo) SetKeyPair(ctx context.Context, user string, k messages.KeyPair) error {
	_, err := r.DB.Exec(ctx, `insert into e2e_keys (user_id, public_key, sealed_key, salt) values ($1, $2, $3, $4)
		on conflict (user_id) do update set public_key = $2, sealed_key = $3, salt = $4, updated_at = now()`,
		user, k.PublicKey, k.SealedKey, k.Salt)
	return err
}

func (r Repo) PublicKeys(ctx context.Context, convID string) (map[string][]byte, error) {
	type row struct {
		user string
		key  []byte
	}
	rows, err := pg.List(ctx, r.DB, func(rw pg.Row) (x row, err error) { return x, rw.Scan(&x.user, &x.key) },
		`select k.user_id, k.public_key from conversation_members m join e2e_keys k on k.user_id = m.user_id
		where m.conversation_id = $1`, convID)
	keys := make(map[string][]byte, len(rows))
	for _, x := range rows {
		keys[x.user] = x.key
	}
	return keys, err
}
