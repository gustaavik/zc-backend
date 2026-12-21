-- +goose Up
alter table events add column visibility text not null default 'public' check (visibility in ('public', 'invite_only'));
create table event_invites (
  event_id   uuid not null references events on delete cascade,
  user_id    uuid not null references users on delete cascade,
  invited_by uuid references users on delete set null,
  created_at timestamptz not null default now(),
  primary key (event_id, user_id)
);
create index event_invites_user on event_invites (user_id);

-- +goose Down
drop table event_invites;
alter table events drop column visibility;
