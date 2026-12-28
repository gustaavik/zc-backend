-- +goose Up
-- Set when the user asks to delete the account: hidden and logged out, and deleted for good a week later.
-- Logging in clears it.
alter table users add column deletion_requested_at timestamptz;
create index users_deletion on users (deletion_requested_at) where deletion_requested_at is not null;

-- +goose Down
drop index users_deletion;
alter table users drop column deletion_requested_at;
