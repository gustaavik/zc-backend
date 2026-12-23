-- +goose Up
-- A user's supporter subscription, copied from Stripe, which owns the truth. One Stripe customer per user.
create table memberships (
  user_id         uuid primary key references users on delete cascade,
  customer_id     text not null unique,
  subscription_id text not null default '', -- the rest is empty until the first payment
  status          text not null default '', -- Stripe's: active, past_due, canceled, …
  billing         text not null default '' check (billing in ('', 'month', 'year')),
  started_at      timestamptz,
  period_end      timestamptz,
  cancels         boolean not null default false, -- ends at period_end instead of renewing
  created_at      timestamptz not null default now()
);

-- On users so the badge comes along wherever a user is shown. It runs out by itself if Stripe goes quiet.
alter table users add column supporter_until timestamptz, add column show_supporter boolean not null default true;

-- +goose Down
alter table users drop column supporter_until, drop column show_supporter;
drop table memberships;
