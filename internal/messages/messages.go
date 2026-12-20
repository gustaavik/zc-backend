// Package messages handles private conversations (1:1 and small groups).
package messages

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zencial/internal/auth"
	"zencial/internal/httpx"
	"zencial/internal/views"
)

type Sender interface {
	Send(userID string, event any)
}

type Pusher interface {
	Push(ctx context.Context, userID, kind, actorName, url string)
}

type Handler struct {
	DB   *pgxpool.Pool
	Live Sender
	Push Pusher // may be nil
}

func (h *Handler) Routes(r chi.Router) {
	r.Get("/conversations", httpx.Handler(h.list).ServeHTTP)
	r.Post("/conversations", httpx.Handler(h.open).ServeHTTP)
	r.Get("/conversations/{id}", httpx.Handler(h.get).ServeHTTP)
	r.Get("/conversations/{id}/messages", httpx.Handler(h.messages).ServeHTTP)
	r.Post("/conversations/{id}/messages", httpx.Handler(h.send).ServeHTTP)
	r.Post("/conversations/{id}/read", httpx.Handler(h.read).ServeHTTP)
}

var convo = `json_build_object('id', c.id, 'last_message_at', c.last_message_at,
	'members', (select json_agg(` + views.User("u") + `) from conversation_members m join users u on u.id = m.user_id
		where m.conversation_id = c.id and m.user_id <> $1),
	'last_message', (select json_build_object('body', x.body, 'sender_id', x.sender_id, 'created_at', x.created_at, 'has_media', x.media_id is not null)
		from messages x where x.conversation_id = c.id order by x.id desc limit 1),
	'unread', (select count(*) from messages x where x.conversation_id = c.id and x.sender_id <> $1 and x.created_at > me.last_read_at))
	from conversations c join conversation_members me on me.conversation_id = c.id and me.user_id = $1`

func (h *Handler) list(w http.ResponseWriter, r *http.Request) error {
	b, err := views.JSON(r.Context(), h.DB, views.List(`select `+convo+` order by c.last_message_at desc limit 100`), auth.UserID(r.Context()))
	return send(w, b, err)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	b, err := views.JSON(r.Context(), h.DB, `select `+convo+` where c.id = $2`, auth.UserID(r.Context()), chi.URLParam(r, "id"))
	return send(w, b, err)
}

func send(w http.ResponseWriter, b []byte, err error) error {
	if err != nil {
		return err
	}
	httpx.JSON(w, 200, b)
	return nil
}

// open returns the existing conversation with exactly these people, or starts one.
func (h *Handler) open(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		UserIDs []string `json:"user_ids"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	me := auth.UserID(r.Context())
	ids := append(slices.DeleteFunc(in.UserIDs, func(s string) bool { return s == me }), me)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) < 2 || len(ids) > 20 {
		return httpx.Invalid("members_invalid")
	}
	var id string
	err := pgx.BeginFunc(r.Context(), h.DB, func(tx pgx.Tx) error {
		// Serialise opens for the same member set so two tabs don't create twins.
		if _, err := tx.Exec(r.Context(), `select pg_advisory_xact_lock(hashtext(array_to_string($1::uuid[], ',')))`, ids); err != nil {
			return err
		}
		err := tx.QueryRow(r.Context(), `select conversation_id from conversation_members group by conversation_id
			having array_agg(user_id order by user_id) = $1::uuid[]`, ids).Scan(&id)
		if err != pgx.ErrNoRows {
			return err
		}
		if err := tx.QueryRow(r.Context(), `insert into conversations default values returning id`).Scan(&id); err != nil {
			return err
		}
		tag, err := tx.Exec(r.Context(), `insert into conversation_members (conversation_id, user_id)
			select $1, u.id from users u where u.id = any($2::uuid[])`, id, ids)
		if err == nil && int(tag.RowsAffected()) != len(ids) {
			return httpx.Invalid("members_invalid")
		}
		return err
	})
	if err != nil {
		return err
	}
	chi.RouteContext(r.Context()).URLParams.Add("id", id)
	return h.get(w, r)
}

func (h *Handler) isMember(ctx context.Context, convID, user string) error {
	var ok bool
	if err := h.DB.QueryRow(ctx, `select exists (select 1 from conversation_members where conversation_id = $1 and user_id = $2)`,
		convID, user).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return httpx.ErrNotFound
	}
	return nil
}

var message = `select json_build_object('id', x.id, 'conversation_id', x.conversation_id, 'body', x.body,
	'created_at', x.created_at, 'sender', ` + views.User("u") + `,
	'media', (select json_build_object('id', m.id, 'kind', m.kind, 'status', m.status, 'width', m.width, 'height', m.height)
		from media m where m.id = x.media_id))
	from messages x join users u on u.id = x.sender_id`

func (h *Handler) messages(w http.ResponseWriter, r *http.Request) error {
	id, me := chi.URLParam(r, "id"), auth.UserID(r.Context())
	if err := h.isMember(r.Context(), id, me); err != nil {
		return err
	}
	before, limit := httpx.Page(r)
	b, err := views.JSON(r.Context(), h.DB, views.List(message+` where x.conversation_id = $1 and ($2::uuid is null or x.id < $2)
		order by x.id desc limit $3`), id, before, limit)
	return send(w, b, err)
}

func (h *Handler) send(w http.ResponseWriter, r *http.Request) error {
	id, me := chi.URLParam(r, "id"), auth.UserID(r.Context())
	if err := h.isMember(r.Context(), id, me); err != nil {
		return err
	}
	var in struct {
		Body    string  `json:"body"`
		MediaID *string `json:"media_id"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	in.Body = strings.TrimSpace(in.Body)
	if in.Body == "" && in.MediaID == nil {
		return httpx.Invalid("message_empty")
	}
	var msgID string
	err := h.DB.QueryRow(r.Context(), `with m as (insert into messages (conversation_id, sender_id, body, media_id)
			values ($1, $2, $3, (select id from media where id = $4::uuid and owner_id = $2)) returning id, created_at),
		c as (update conversations set last_message_at = (select created_at from m) where id = $1)
		select id from m`, id, me, in.Body, in.MediaID).Scan(&msgID)
	if err != nil {
		return err
	}
	b, err := views.JSON(r.Context(), h.DB, message+` where x.id = $1`, msgID)
	if err != nil {
		return err
	}
	h.fanOut(r.Context(), id, me, b)
	httpx.JSON(w, http.StatusCreated, b)
	return nil
}

func (h *Handler) fanOut(ctx context.Context, convID, sender string, msg []byte) {
	rows, err := h.DB.Query(ctx, `select user_id from conversation_members where conversation_id = $1`, convID)
	if err != nil {
		return
	}
	members, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	var senderName string
	h.DB.QueryRow(ctx, `select display_name from users where id = $1`, sender).Scan(&senderName)
	for _, m := range members {
		h.Live.Send(m, map[string]any{"type": "message", "message": rawJSON(msg)})
		if m != sender && h.Push != nil {
			go h.Push.Push(context.WithoutCancel(ctx), m, "message", senderName, "/messages/"+convID)
		}
	}
}

func (h *Handler) read(w http.ResponseWriter, r *http.Request) error {
	_, err := h.DB.Exec(r.Context(), `update conversation_members set last_read_at = now() where conversation_id = $1 and user_id = $2`,
		chi.URLParam(r, "id"), auth.UserID(r.Context()))
	if err != nil {
		return err
	}
	httpx.NoContent(w)
	return nil
}

type rawJSON []byte

func (j rawJSON) MarshalJSON() ([]byte, error) { return j, nil }
