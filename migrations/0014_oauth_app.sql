-- +goose Up
-- The native app signs in through the system browser. It can't read the browser's cookie, so the callback hands it
-- a one-time code, which only the app that started the flow can redeem (it holds the verifier of app_challenge).
alter table oauth_states add column app_challenge text not null default '';

create table oauth_app_codes (
  code       text primary key,
  session    text not null,
  challenge  text not null,
  expires_at timestamptz not null
);

-- +goose Down
drop table oauth_app_codes;
alter table oauth_states drop column app_challenge;
