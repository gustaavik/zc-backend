-- +goose Up
-- Orders whose buyer has asked their bank for the money back. While a row is here, no money moves.
create table order_disputes (
  order_id   uuid primary key references orders,
  created_at timestamptz not null default now()
);

-- +goose Down
drop table order_disputes;
