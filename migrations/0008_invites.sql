-- +goose Up
create table invites (
  id         uuid primary key default uuidv7(),
  code       text not null unique check (code ~ '^[A-Z0-9]{8}$'),
  note       text not null default '' check (length(note) <= 200),
  max_uses   int not null default 1 check (max_uses between 1 and 1000),
  uses       int not null default 0,
  expires_at timestamptz,
  revoked_at timestamptz,
  created_by uuid references users on delete set null,
  created_at timestamptz not null default now()
);
alter table users add column invite_id uuid references invites on delete set null;
alter table oauth_states add column invite text not null default '';

-- +goose Down
alter table oauth_states drop column invite;
alter table users drop column invite_id;
drop table invites;
