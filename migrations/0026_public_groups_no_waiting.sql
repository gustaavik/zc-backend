-- +goose Up
-- Opening a private community now lets in those who were waiting; do the same for the ones opened before.
update community_members m set status = 'active' from communities c
where c.id = m.community_id and c.visibility = 'public' and m.status = 'pending';

-- +goose Down
select 1; -- who was waiting isn't known anymore
