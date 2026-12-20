-- +goose Up
-- restored: a highlight deleted on the Kobo was taken out of the trash here
-- (pass-4 review, finding 4). Kobo's cloud does not have it, so missing from
-- the cloud's set is no new deletion. Cleared when a Kobo or its cloud sends
-- the highlight again, or names it as deleted.
ALTER TABLE annotations ADD COLUMN restored INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE annotations DROP COLUMN restored;
