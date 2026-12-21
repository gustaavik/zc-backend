-- +goose Up
-- The one-live-order trigger and HasOpenOrder look orders up by listing; 0003 dropped the index that covered it.
create index orders_listing on orders (listing_id);

-- +goose Down
drop index orders_listing;
