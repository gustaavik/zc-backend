-- +goose Up
-- access_revoked_until null means until an admin lifts it. name_hidden: the name itself was the problem.
alter table users add column access_revoked_until timestamptz, add column name_hidden boolean not null default false;
update users set name_hidden = true where access_revoked_at is not null;

-- What moderators have done about a user, for the next time something happens.
create table sanctions (
  id         uuid primary key default uuidv7(),
  user_id    uuid not null references users on delete cascade,
  kind       text not null check (kind in ('warning', 'suspension', 'restored', 'content_removed')),
  reason     text not null default '' check (reason in ('', 'name', 'harassment', 'spam', 'illegal', 'other')),
  note       text not null default '' check (length(note) <= 1000), -- the user gets this by email
  until      timestamptz,
  by_id      uuid references users on delete set null,
  created_at timestamptz not null default now()
);
create index sanctions_user on sanctions (user_id, id desc);
insert into sanctions (user_id, kind, reason, created_at)
  select id, 'suspension', 'name', access_revoked_at from users where access_revoked_at is not null;

-- Who a report is about, kept because removed content can't tell any more.
alter table reports add column author_id uuid references users on delete set null;
update reports r set author_id = case r.subject_type
  when 'post' then (select author_id from posts where id = r.subject_id)
  when 'comment' then (select author_id from comments where id = r.subject_id)
  when 'listing' then (select seller_id from listings where id = r.subject_id)
  when 'event' then (select host_id from events where id = r.subject_id)
  when 'community' then (select owner_id from communities where id = r.subject_id)
  when 'message' then (select sender_id from messages where id = r.subject_id)
  when 'user' then (select id from users where id = r.subject_id) end;
create index reports_author on reports (author_id);

-- Blocking works both ways: neither sees or reaches the other.
create table blocks (
  blocker_id uuid not null references users on delete cascade,
  blocked_id uuid not null references users on delete cascade,
  created_at timestamptz not null default now(),
  primary key (blocker_id, blocked_id),
  check (blocker_id <> blocked_id)
);
create index blocks_blocked on blocks (blocked_id);

-- +goose Down
drop table blocks;
alter table reports drop column author_id;
drop table sanctions;
alter table users drop column access_revoked_until, drop column name_hidden;
