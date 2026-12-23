-- +goose Up
-- Linking or verifying from the native app now finishes when the app redeems its code, so the code carries the identity.
alter table oauth_app_codes
  add column provider  text not null default '',
  add column subject   text not null default '',
  add column link_user uuid references users on delete cascade;

-- Deleting media checks these columns once per file; without an index each check read the whole table.
create index messages_media on messages (media_id) where media_id is not null;
create index users_avatar on users (avatar_id) where avatar_id is not null;
create index users_cover on users (cover_id) where cover_id is not null;

-- Posts deleted before now kept their media; let go of it, so the orphan cleanup removes the files.
delete from post_media where post_id in (select id from posts where deleted_at is not null);

-- +goose Down
drop index messages_media, users_avatar, users_cover;
alter table oauth_app_codes drop column provider, drop column subject, drop column link_user;
