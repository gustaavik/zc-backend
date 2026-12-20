-- +goose Up
-- Email confirmation. Separate from verified_at, which is the public "Verified with MitID" badge.
alter table users add column email_verified_at timestamptz;
-- Social-only accounts were created from an email the provider had verified.
update users set email_verified_at = created_at where password_hash is null;

create table email_verifications (
  token_hash bytea primary key,
  user_id    uuid not null references users on delete cascade,
  expires_at timestamptz not null
);

-- +goose Down
drop table email_verifications;
alter table users drop column email_verified_at;
