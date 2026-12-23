-- +goose Up
-- A post can carry a poll; its body is the question. Options never change once posted, so votes point at their position.
create table polls (
  post_id uuid primary key references posts on delete cascade,
  options text[] not null check (cardinality(options) between 2 and 6),
  ends_at timestamptz not null
);
create table poll_votes (
  post_id    uuid not null references polls on delete cascade,
  user_id    uuid not null references users on delete cascade,
  choice     int not null check (choice >= 0), -- index into options, from 0
  created_at timestamptz not null default now(),
  primary key (post_id, user_id)
);
create index on poll_votes (user_id);

-- +goose Down
drop table poll_votes;
drop table polls;
