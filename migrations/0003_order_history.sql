-- +goose Up
-- Orders are bookkeeping records: once written, a row never changes. An order's header holds what was agreed
-- at purchase; every change of state is a new row in order_events, so the history is the table itself.
create table order_events (
  id               uuid primary key default uuidv7(),
  order_id         uuid not null references orders,
  status           text not null check (status in ('pending', 'paid', 'shipped', 'completed', 'cancelled', 'refunded')),
  checkout_session text unique,
  payment_intent   text,
  transfer_id      text,
  created_at       timestamptz not null default now()
);
create index order_events_order on order_events (order_id, id);
create index order_events_intent on order_events (payment_intent) where payment_intent is not null;

-- Backfill, one stage at a time so ids (uuidv7) follow each order's real sequence.
insert into order_events (order_id, status, checkout_session, created_at) select id, 'pending', checkout_session, created_at from orders;
insert into order_events (order_id, status, payment_intent, created_at) select id, 'paid', payment_intent, paid_at from orders where paid_at is not null;
insert into order_events (order_id, status, created_at) select id, 'shipped', shipped_at from orders where shipped_at is not null;
insert into order_events (order_id, status, transfer_id, created_at) select id, 'completed', transfer_id, completed_at from orders where completed_at is not null;
-- The old rows did not record when these happened.
insert into order_events (order_id, status) select id, status from orders where status in ('cancelled', 'refunded');

drop index orders_one_live;
alter table orders drop column status, drop column checkout_session, drop column payment_intent, drop column transfer_id,
  drop column paid_at, drop column shipped_at, drop column completed_at;

-- The current state of each order, folded from its events. Read orders through this; write events.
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

-- +goose StatementBegin
create function append_only() returns trigger language plpgsql as $$
begin
  raise exception '% is append-only (%)', tg_table_name, tg_op using errcode = 'restrict_violation';
end $$;
-- +goose StatementEnd

-- +goose StatementBegin
-- The one change allowed on an order: a deleted account or listing loses its link (on delete set null, GDPR).
create function orders_unlink_only() returns trigger language plpgsql as $$
begin
  if (new.listing_id is null or new.listing_id = old.listing_id)
    and (new.buyer_id is null or new.buyer_id = old.buyer_id)
    and (new.seller_id is null or new.seller_id = old.seller_id)
    and (to_jsonb(new) - '{listing_id,buyer_id,seller_id}'::text[]) = (to_jsonb(old) - '{listing_id,buyer_id,seller_id}'::text[]) then
    return new;
  end if;
  raise exception 'orders is append-only (UPDATE)' using errcode = 'restrict_violation';
end $$;
-- +goose StatementEnd

-- +goose StatementBegin
-- At most one live order per listing. The listing lock makes concurrent buyers queue here.
create function orders_one_live() returns trigger language plpgsql as $$
begin
  perform 1 from listings where id = new.listing_id for update;
  if exists (select 1 from order_state where listing_id = new.listing_id and status in ('pending', 'paid', 'shipped')) then
    raise exception 'listing % already has a live order', new.listing_id using errcode = 'unique_violation';
  end if;
  return new;
end $$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Events are taken one at a time per order and must follow the state machine.
create function order_event_next() returns trigger language plpgsql as $$
declare prev text;
begin
  perform 1 from orders where id = new.order_id for update;
  -- Stamp after the lock so id order is the order events really happened in.
  new.id := uuidv7();
  new.created_at := clock_timestamp();
  select status into prev from order_events where order_id = new.order_id order by id desc limit 1;
  if coalesce(prev, '') || '>' || new.status <> all (array['>pending', 'pending>pending', 'pending>paid', 'pending>cancelled',
      'paid>shipped', 'paid>completed', 'paid>refunded', 'shipped>completed', 'shipped>refunded']) then
    raise exception 'order % cannot go from % to %', new.order_id, coalesce(prev, 'nothing'), new.status using errcode = 'check_violation';
  end if;
  return new;
end $$;
-- +goose StatementEnd

create trigger orders_one_live before insert on orders for each row execute function orders_one_live();
create trigger orders_unlink_only before update on orders for each row execute function orders_unlink_only();
create trigger orders_append_only before delete on orders for each row execute function append_only();
create trigger orders_no_truncate before truncate on orders for each statement execute function append_only();
create trigger order_events_next before insert on order_events for each row execute function order_event_next();
create trigger order_events_append_only before update or delete on order_events for each row execute function append_only();
create trigger order_events_no_truncate before truncate on order_events for each statement execute function append_only();

-- +goose Down
drop view order_state;
alter table orders add column status text not null default 'pending'
    check (status in ('pending', 'paid', 'shipped', 'completed', 'cancelled', 'refunded')),
  add column checkout_session text unique, add column payment_intent text unique, add column transfer_id text,
  add column paid_at timestamptz, add column shipped_at timestamptz, add column completed_at timestamptz;
drop trigger orders_unlink_only on orders;
update orders o set status = s.status, checkout_session = s.checkout_session, payment_intent = s.payment_intent,
  transfer_id = s.transfer_id, paid_at = s.paid_at, shipped_at = s.shipped_at, completed_at = s.completed_at
from (select e.order_id, (array_agg(e.status order by e.id desc))[1] status, max(e.checkout_session) checkout_session,
    max(e.payment_intent) payment_intent, max(e.transfer_id) transfer_id,
    max(e.created_at) filter (where e.status = 'paid') paid_at, max(e.created_at) filter (where e.status = 'shipped') shipped_at,
    max(e.created_at) filter (where e.status = 'completed') completed_at
  from order_events e group by e.order_id) s where s.order_id = o.id;
drop table order_events;
drop trigger orders_one_live on orders;
drop trigger orders_append_only on orders;
drop trigger orders_no_truncate on orders;
drop function orders_one_live, orders_unlink_only, order_event_next, append_only;
create unique index orders_one_live on orders (listing_id) where status in ('pending', 'paid', 'shipped');
