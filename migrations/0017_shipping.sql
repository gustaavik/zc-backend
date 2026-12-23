-- +goose Up
-- One saved address per user: where their orders go and where what they sell is sent from.
-- Only the countries where online ordering works can be saved.
create table addresses (
  user_id     uuid primary key references users on delete cascade,
  name        text not null,
  line1       text not null,
  line2       text not null default '',
  postal_code text not null,
  city        text not null,
  country     text not null check (country in ('DK', 'SE', 'NO')),
  phone       text not null,
  updated_at  timestamptz not null default now()
);

-- Empty means local pickup only.
alter table listings add column parcel_size text not null default '' check (parcel_size in ('', 's', 'm', 'l'));

-- What the buyer paid for shipping, on top of amount_minor.
alter table orders add column shipping_minor bigint not null default 0 check (shipping_minor >= 0);

-- The addresses an order was made with. They hang on the user, not the order: erasing the account or the
-- retention job removes them, while the order itself stays for bookkeeping.
create table order_addresses (
  order_id    uuid not null references orders,
  role        text not null check (role in ('buyer', 'seller')),
  user_id     uuid not null references users on delete cascade,
  name        text not null,
  line1       text not null,
  line2       text not null,
  postal_code text not null,
  city        text not null,
  country     text not null,
  phone       text not null,
  primary key (order_id, role)
);
create index order_addresses_user on order_addresses (user_id);

-- How an order is sent. Orders from before this migration have no row; their seller ships by hand.
create table order_shipping (
  order_id        uuid primary key references orders,
  carrier         text not null check (carrier in ('gls', 'postnord')),
  product_code    text not null,
  service_codes   text not null,
  parcel_size     text not null check (parcel_size in ('s', 'm', 'l')),
  shipment_id     bigint unique, -- set with the two below when the label is booked
  tracking_number text not null default '',
  booked_at       timestamptz
);

-- o.* was expanded when the view was made, so it needs remaking to include shipping_minor.
drop view order_state;
create view order_state as
select o.*, s.status, s.checkout_session, s.payment_intent, s.transfer_id, s.paid_at, s.shipped_at, s.completed_at
from orders o cross join lateral (
  select (array_agg(e.status order by e.id desc))[1] as status,
    max(e.checkout_session) as checkout_session, max(e.payment_intent) as payment_intent, max(e.transfer_id) as transfer_id,
    max(e.created_at) filter (where e.status = 'paid') as paid_at,
    max(e.created_at) filter (where e.status = 'shipped') as shipped_at,
    max(e.created_at) filter (where e.status = 'completed') as completed_at
  from order_events e where e.order_id = o.id
) s;

-- +goose Down
drop view order_state;
drop table order_shipping, order_addresses, addresses;
alter table orders drop column shipping_minor;
alter table listings drop column parcel_size;
create view order_state as
select o.*, s.status, s.checkout_session, s.payment_intent, s.transfer_id, s.paid_at, s.shipped_at, s.completed_at
from orders o cross join lateral (
  select (array_agg(e.status order by e.id desc))[1] as status,
    max(e.checkout_session) as checkout_session, max(e.payment_intent) as payment_intent, max(e.transfer_id) as transfer_id,
    max(e.created_at) filter (where e.status = 'paid') as paid_at,
    max(e.created_at) filter (where e.status = 'shipped') as shipped_at,
    max(e.created_at) filter (where e.status = 'completed') as completed_at
  from order_events e where e.order_id = o.id
) s;
