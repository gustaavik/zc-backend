-- +goose Up
-- Moderators can change someone's name. The note starts with the old and the new one, so it needs more room.
alter table sanctions drop constraint sanctions_kind_check, drop constraint sanctions_note_check,
  add constraint sanctions_kind_check check (kind in ('warning', 'suspension', 'restored', 'content_removed', 'renamed')),
  add constraint sanctions_note_check check (length(note) <= 1300);

-- +goose Down
delete from sanctions where kind = 'renamed';
alter table sanctions drop constraint sanctions_kind_check, drop constraint sanctions_note_check,
  add constraint sanctions_kind_check check (kind in ('warning', 'suspension', 'restored', 'content_removed')),
  add constraint sanctions_note_check check (length(note) <= 1000);
