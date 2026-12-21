-- +goose Up
-- One emoji reaction per member per message. In encrypted conversations the emoji is sealed with the
-- message's own key (iv || AES-GCM(padded emoji)), so the server can't read it; plaintext ones keep emoji.
create table message_reactions (
  message_id uuid not null references messages on delete cascade,
  user_id    uuid not null references users on delete cascade,
  emoji      text check (octet_length(emoji) between 1 and 32),
  ciphertext bytea check (octet_length(ciphertext) <= 128),
  created_at timestamptz not null default now(),
  primary key (message_id, user_id),
  check ((emoji is null) <> (ciphertext is null))
);

-- +goose Down
drop table message_reactions;
