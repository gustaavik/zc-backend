-- +goose Up
alter table users
  add column posts_visibility    text not null default 'everyone' check (posts_visibility in ('everyone', 'friends', 'only_me')),
  add column friends_visibility  text not null default 'everyone' check (friends_visibility in ('everyone', 'friends', 'only_me')),
  add column location_visibility text not null default 'everyone' check (location_visibility in ('everyone', 'friends', 'only_me')),
  add column requests_from       text not null default 'everyone' check (requests_from in ('everyone', 'friends_of_friends', 'nobody'));

-- +goose Down
alter table users drop column posts_visibility, drop column friends_visibility,
  drop column location_visibility, drop column requests_from;
