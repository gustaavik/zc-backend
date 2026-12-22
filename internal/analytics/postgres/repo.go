// Package postgres implements analytics.Repository.
package postgres

import (
	"context"

	"zencial/internal/analytics"
	"zencial/internal/platform/pg"
)

type Repo struct{ DB pg.DB }

var _ analytics.Repository = Repo{}

func (r Repo) Stats(ctx context.Context) (s analytics.Stats, err error) {
	err = r.DB.QueryRow(ctx, `select
		(select count(*) from users),
		(select count(*) from users where created_at > now() - interval '7 days'),
		(select count(*) from users where created_at > now() - interval '30 days'),
		(select count(distinct user_id) from user_activity where day = current_date),
		(select count(distinct user_id) from user_activity where day > current_date - 7),
		(select count(distinct user_id) from user_activity where day > current_date - 30),
		(select coalesce(avg(minutes), 0)::float8 from user_activity where day > current_date - 30),
		(select count(*) from messages),
		(select count(*) from messages where created_at > now() - interval '7 days'),
		(select count(*) from messages where created_at > now() - interval '30 days'),
		(select count(*) from posts where deleted_at is null),
		(select count(*) from posts where deleted_at is null and created_at > now() - interval '30 days'),
		(select count(*) from comments where deleted_at is null),
		(select count(*) from comments where deleted_at is null and created_at > now() - interval '30 days')`).Scan(
		&s.Users, &s.Users7d, &s.Users30d, &s.Active1d, &s.Active7d, &s.Active30d, &s.AvgMinutes,
		&s.Messages, &s.Messages7d, &s.Messages30d, &s.Posts, &s.Posts30d, &s.Comments, &s.Comments30d)
	if err != nil {
		return
	}
	s.Days, err = pg.List(ctx, r.DB, func(row pg.Row) (d analytics.Day, err error) {
		err = row.Scan(&d.Day, &d.Signups, &d.Active, &d.Messages)
		return
	}, `with days as (select generate_series(current_date - 29, current_date, interval '1 day')::date as day)
		select d.day, coalesce(u.n, 0), coalesce(a.n, 0), coalesce(m.n, 0) from days d
		left join (select created_at::date as day, count(*) as n from users where created_at >= current_date - 29 group by 1) u using (day)
		left join (select day, count(*) as n from user_activity where day >= current_date - 29 group by 1) a using (day)
		left join (select created_at::date as day, count(*) as n from messages where created_at >= current_date - 29 group by 1) m using (day)
		order by d.day`)
	return
}

func (r Repo) Record(ctx context.Context, users []string) error {
	// join users so an account deleted during the minute doesn't fail the whole batch
	_, err := r.DB.Exec(ctx, `insert into user_activity (user_id, day, minutes)
		select id, current_date, 1 from users where id = any($1::uuid[])
		on conflict (user_id, day) do update set minutes = user_activity.minutes + 1`, users)
	return err
}

func (r Repo) Prune(ctx context.Context) error {
	_, err := r.DB.Exec(ctx, `delete from user_activity where day <= current_date - 30`)
	return err
}

func (r Repo) IsAdmin(ctx context.Context, user string) (ok bool, err error) {
	err = r.DB.QueryRow(ctx, `select is_admin from users where id = $1`, user).Scan(&ok)
	return
}
