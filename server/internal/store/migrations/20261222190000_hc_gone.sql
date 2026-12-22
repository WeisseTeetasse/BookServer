-- +goose Up
-- A Hardcover record that a book here is linked to can be merged into
-- another one, or deleted (hardcover/gone.go).
ALTER TABLE hc_books ADD COLUMN canonical_id INTEGER;             -- merged into this record
ALTER TABLE hc_books ADD COLUMN missing_since DATETIME;           -- first answer without it; NULL: it was there
ALTER TABLE hc_books ADD COLUMN gone INTEGER NOT NULL DEFAULT 0;  -- 1 = deleted: missing for a while

-- The merged or deleted record the owner chose to stay linked to.
ALTER TABLE hc_matches ADD COLUMN kept_hc_id INTEGER;

-- +goose Down
DELETE FROM review_items WHERE kind = 'hardcover.gone';
ALTER TABLE hc_matches DROP COLUMN kept_hc_id;
ALTER TABLE hc_books DROP COLUMN gone;
ALTER TABLE hc_books DROP COLUMN missing_since;
ALTER TABLE hc_books DROP COLUMN canonical_id;
