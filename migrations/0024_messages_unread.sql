-- +goose Up
-- Unread counts look for messages newer than last_read_at.
create index messages_unread on messages (conversation_id, created_at);

-- +goose Down
drop index messages_unread;
