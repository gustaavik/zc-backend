-- +goose Up
create table listing_communities (
  listing_id   uuid not null references listings on delete cascade,
  community_id uuid not null references communities on delete cascade,
  primary key (listing_id, community_id)
);
create index listing_communities_community on listing_communities (community_id, listing_id desc);

-- +goose Down
drop table listing_communities;
