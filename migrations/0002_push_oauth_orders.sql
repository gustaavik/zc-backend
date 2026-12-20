-- +goose Up
create table push_subscriptions (
  endpoint   text primary key,
  user_id    uuid not null references users on delete cascade,
  p256dh     text not null,
  auth       text not null,
  created_at timestamptz not null default now()
);
create index push_subscriptions_user on push_subscriptions (user_id);

create table oauth_identities (
  provider   text not null check (provider in ('google', 'apple', 'mitid')),
  subject    text not null,
  user_id    uuid not null references users on delete cascade,
  created_at timestamptz not null default now(),
  primary key (provider, subject)
);
create index oauth_identities_user on oauth_identities (user_id);

create table oauth_states (
  state      text primary key,
  provider   text not null,
  verifier   text not null,
  nonce      text not null,
  link_user  uuid references users on delete cascade, -- set when linking to a logged-in account
  next       text not null default '/',
  expires_at timestamptz not null
);

alter table users add column stripe_account_id text unique;
alter table users add column stripe_payouts_enabled boolean not null default false;

create table orders (
  id                 uuid primary key default uuidv7(),
  -- Orders are bookkeeping records (bogføringsloven: keep 5 years), so they outlive accounts and listings.
  listing_id         uuid references listings on delete set null,
  buyer_id           uuid references users on delete set null,
  seller_id          uuid references users on delete set null,
  title              text not null,
  amount_minor       bigint not null check (amount_minor > 0),
  fee_minor          bigint not null check (fee_minor >= 0),
  currency           text not null check (currency in ('DKK', 'EUR')),
  status             text not null default 'pending'
                     check (status in ('pending', 'paid', 'shipped', 'completed', 'cancelled', 'refunded')),
  checkout_session   text unique,
  payment_intent     text unique,
  transfer_id        text,
  paid_at            timestamptz,
  shipped_at         timestamptz,
  completed_at       timestamptz,
  created_at         timestamptz not null default now()
);
create index orders_buyer on orders (buyer_id, id desc);
create index orders_seller on orders (seller_id, id desc);
-- At most one live order per listing.
create unique index orders_one_live on orders (listing_id) where status in ('pending', 'paid', 'shipped');

create table stripe_events (
  id          text primary key,
  received_at timestamptz not null default now()
);

-- +goose Down
drop table stripe_events, orders, oauth_states, oauth_identities, push_subscriptions;
alter table users drop column stripe_account_id, drop column stripe_payouts_enabled;
