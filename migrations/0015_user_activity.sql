-- +goose Up
-- Minutes each user was online per day (UTC), for the admin analytics page.
create table user_activity (
  user_id uuid not null references users on delete cascade,
  day     date not null,
  minutes int  not null default 0,
  primary key (user_id, day)
);
create index user_activity_day on user_activity (day);

-- +goose Down
drop table user_activity;
