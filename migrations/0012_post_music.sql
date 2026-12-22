-- +goose Up
-- the song a post plays: a catalogue (Deezer) track id plus what to show without asking the catalogue
alter table posts
  add column music_id     text check (length(music_id) <= 40),
  add column music_title  text check (length(music_title) <= 300),
  add column music_artist text check (length(music_artist) <= 300),
  add column music_cover  text check (length(music_cover) <= 1000);

-- +goose Down
alter table posts drop column music_id, drop column music_title, drop column music_artist, drop column music_cover;
