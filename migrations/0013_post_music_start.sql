-- +goose Up
-- where the post's 15-second clip starts inside the catalogue's 30-second preview
alter table posts add column music_start smallint not null default 0 check (music_start between 0 and 15);

-- +goose Down
alter table posts drop column music_start;
