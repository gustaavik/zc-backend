// Package postgres implements membership.Repository.
package postgres

import (
	"context"
	"time"

	"zencial/internal/core"
	"zencial/internal/membership"
	"zencial/internal/platform/pg"
)

type Repo struct{ DB pg.DB }

var _ membership.Repository = Repo{}

const selectMember = `select u.id, u.email::text, u.locale, coalesce(m.customer_id, ''), coalesce(m.subscription_id, ''),
	coalesce(m.status, ''), coalesce(m.billing, ''), m.started_at, m.period_end, coalesce(m.cancels, false)
	from users u `

func scan(r pg.Row) (m membership.Member, err error) {
	var started, end *time.Time
	s := &m.Subscription
	err = r.Scan(&m.UserID, &m.Email, &m.Locale, &m.CustomerID, &s.ID, &s.Status, &s.Interval, &started, &end, &s.Cancels)
	if started != nil {
		s.StartedAt = *started
	}
	if end != nil {
		s.PeriodEnd = *end
	}
	return
}

func (r Repo) Member(ctx context.Context, userID string) (membership.Member, error) {
	return scan(r.DB.QueryRow(ctx, selectMember+`left join memberships m on m.user_id = u.id where u.id = $1`, userID))
}

func (r Repo) UserOf(ctx context.Context, customer string) (id string, err error) {
	err = r.DB.QueryRow(ctx, `select user_id from memberships where customer_id = $1`, customer).Scan(&id)
	return
}

func (r Repo) SetCustomer(ctx context.Context, userID, customer string) (id string, err error) {
	// The no-op update makes the existing row come back.
	err = r.DB.QueryRow(ctx, `insert into memberships (user_id, customer_id) values ($1, $2)
		on conflict (user_id) do update set customer_id = memberships.customer_id returning customer_id`, userID, customer).Scan(&id)
	return
}

func (r Repo) Refresh(ctx context.Context, userID string, fetch func(string) (membership.Subscription, error)) (m membership.Member, started bool, err error) {
	err = r.DB.Tx(ctx, func(tx pg.DB) error {
		if m, err = scan(tx.QueryRow(ctx, selectMember+`join memberships m on m.user_id = u.id where u.id = $1 for update of m`, userID)); err != nil {
			return err
		}
		sub, err := fetch(m.CustomerID)
		if err != nil || sub.ID == "" {
			return err
		}
		started, m.Subscription = sub.ID != m.Subscription.ID, sub
		if _, err := tx.Exec(ctx, `update memberships set subscription_id = $2, status = $3, billing = $4, started_at = $5,
			period_end = $6, cancels = $7 where user_id = $1`,
			userID, sub.ID, sub.Status, sub.Interval, sub.StartedAt, sub.PeriodEnd, sub.Cancels); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `update users set supporter_until = $2 where id = $1`, userID, sub.SupporterUntil()); err != nil {
			return err
		}
		if !sub.Live() { // whoever runs the community stays
			_, err = tx.Exec(ctx, `delete from community_members where user_id = $1 and role = 'member'
				and community_id = (select id from communities where slug = $2)`, userID, core.SupporterCommunity)
		} else if started {
			var n int64
			n, err = tx.Exec(ctx, `insert into community_members (community_id, user_id)
				select id, $1 from communities where slug = $2 on conflict do nothing`, userID, core.SupporterCommunity)
			m.JoinedCommunity = n > 0
		}
		return err
	})
	return
}
