-- +goose Up
create table listing_communities (
  listing_id   uuid not null references listings on delete cascade,
  community_id uuid not null references communities on delete cascade,
  primary key (listing_id, community_id)
);
create index listing_communities_community on listing_communities (community_id, listing_id desc);
-- the post announcing a listing in a group's feed
alter table posts add column listing_id uuid references listings on delete set null;

-- +goose Down
alter table posts drop column listing_id;
drop table listing_communities;
