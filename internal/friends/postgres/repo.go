// Package postgres implements friends.Repository.
package postgres

import (
	"context"

	"zencial/internal/core"
	"zencial/internal/friends"
	"zencial/internal/platform/pg"
)

type Repo struct{ pg.DB } // embedded for IsAdmin

var _ friends.Repository = Repo{}

func scanUser(r pg.Row) (u core.UserRef, err error) { return u, r.Scan(pg.UserDest(&u)...) }

func (r Repo) Friends(ctx context.Context, viewer, userID string) ([]core.UserRef, error) {
	return pg.List(ctx, r.DB, scanUser, `select `+pg.UserCols("u")+` from friendships f
		join users u on u.id = case when f.requester_id = $1 then f.addressee_id else f.requester_id end
		join users o on o.id = $1
		where f.status = 'accepted' and $1 in (f.requester_id, f.addressee_id)
		and `+pg.CanView("o.friends_visibility", "o.id", "$2")+` and not `+pg.Blocked("u.id", "$2")+` order by u.display_name`, userID, viewer)
}

func (r Repo) TakesRequests(ctx context.Context, from, userID string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select `+pg.TakesRequests("o", "$1")+` from users o where o.id = $2`, from, userID).Scan(&ok)
	return
}

func (r Repo) Requests(ctx context.Context, userID string) (q friends.Requests, err error) {
	if q.Incoming, err = pg.List(ctx, r.DB, scanUser, `select `+pg.UserCols("u")+` from friendships f
		join users u on u.id = f.requester_id where f.addressee_id = $1 and f.status = 'pending' order by f.created_at desc`, userID); err != nil {
		return
	}
	q.Outgoing, err = pg.List(ctx, r.DB, scanUser, `select `+pg.UserCols("u")+` from friendships f
		join users u on u.id = f.addressee_id where f.requester_id = $1 and f.status = 'pending' order by f.created_at desc`, userID)
	return
}

func (r Repo) Accept(ctx context.Context, me, them string) (bool, error) {
	n, err := r.DB.Exec(ctx, `update friendships set status = 'accepted'
		where requester_id = $2 and addressee_id = $1 and status = 'pending'`, me, them)
	return n == 1, err
}

func (r Repo) Request(ctx context.Context, me, them string) (bool, error) {
	n, err := r.DB.Exec(ctx, `insert into friendships (requester_id, addressee_id) values ($1, $2) on conflict do nothing`, me, them)
	return n == 1, err
}

func (r Repo) Remove(ctx context.Context, me, them string) error {
	_, err := r.DB.Exec(ctx, `delete from friendships where
		(requester_id = $1 and addressee_id = $2) or (requester_id = $2 and addressee_id = $1)`, me, them)
	return err
}

// Block also ends the friendship, or a request either way.
func (r Repo) Block(ctx context.Context, me, them string) error {
	return r.DB.Tx(ctx, func(tx pg.DB) error {
		if _, err := tx.Exec(ctx, `insert into blocks (blocker_id, blocked_id) values ($1, $2) on conflict do nothing`, me, them); err != nil {
			return err
		}
		return Repo{tx}.Remove(ctx, me, them)
	})
}

func (r Repo) Unblock(ctx context.Context, me, them string) error {
	_, err := r.DB.Exec(ctx, `delete from blocks where blocker_id = $1 and blocked_id = $2`, me, them)
	return err
}

func (r Repo) Blocks(ctx context.Context, me string) ([]core.UserRef, error) {
	return pg.List(ctx, r.DB, scanUser, `select `+pg.UserCols("u")+` from blocks b join users u on u.id = b.blocked_id
		where b.blocker_id = $1 order by b.created_at desc`, me)
}
