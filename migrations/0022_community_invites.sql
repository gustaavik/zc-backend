-- +goose Up
-- One row per inviter: an invite skips approval only while its sender moderates the community.
create table community_invites (
  community_id uuid not null references communities on delete cascade,
  user_id      uuid not null references users on delete cascade,
  invited_by   uuid not null references users on delete cascade,
  created_at   timestamptz not null default now(),
  primary key (community_id, user_id, invited_by)
);
create index community_invites_user on community_invites (user_id);

-- +goose Down
drop table community_invites;
