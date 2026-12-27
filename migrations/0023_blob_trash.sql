-- +goose Up
-- Storage keys of files that must go. The trigger sees every way a media row disappears (cascades too), so a key
-- can't be lost when storage is down; the hourly cleanup deletes the files and empties the table.
create table blob_trash (key text primary key);

-- +goose StatementBegin
create function trash_blobs() returns trigger language plpgsql as $$
begin
  insert into blob_trash select k from unnest(array[old.key, old.out_key, old.poster_key]) k where k is not null
    on conflict do nothing;
  return null;
end $$;
-- +goose StatementEnd
create trigger media_trash_blobs after delete on media for each row execute function trash_blobs();

-- +goose Down
drop trigger media_trash_blobs on media;
drop function trash_blobs;
drop table blob_trash;
