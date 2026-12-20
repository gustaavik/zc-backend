-- +goose Up
-- End-to-end encrypted messages. The server only ever holds public keys, private keys sealed under a passphrase
-- it never sees, and ciphertext. Older messages keep their plaintext body.
create table e2e_keys (
  user_id    uuid primary key references users on delete cascade,
  public_key bytea not null,  -- X-Wing (ML-KEM-768 + X25519)
  sealed_key bytea not null,  -- AES-GCM(argon2id(passphrase, salt), seed): iv || ciphertext
  salt       bytea not null,
  updated_at timestamptz not null default now()
);

alter table messages
  add column ciphertext bytea,
  add column keys       jsonb;  -- user id -> base64(kem ciphertext || wrapped message key), one per member

-- Encrypted attachments are opaque bytes the server stores as uploaded.
alter table media drop constraint media_kind_check,
  add constraint media_kind_check check (kind in ('image', 'video', 'blob'));

-- +goose Down
delete from media where kind = 'blob';
alter table media drop constraint media_kind_check,
  add constraint media_kind_check check (kind in ('image', 'video'));
alter table messages drop column ciphertext, drop column keys;
drop table e2e_keys;
