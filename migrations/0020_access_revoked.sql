-- +goose Up
-- Set when a moderator closes the account for its name: no session works, and their name and profile are hidden.
alter table users add column access_revoked_at timestamptz;

-- +goose Down
alter table users drop column access_revoked_at;
