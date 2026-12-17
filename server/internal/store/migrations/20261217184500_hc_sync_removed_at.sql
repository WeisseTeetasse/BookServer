-- +goose Up
-- When a book was taken off the Hardcover shelves (agreed status ''), so a
-- newer status change in the library can put it back (owner, 2026-12-17:
-- newest change wins). Books already off Hardcover count from their last
-- comparison.
ALTER TABLE hc_sync_base ADD COLUMN removed_at DATETIME;
UPDATE hc_sync_base SET removed_at = synced_at WHERE status = '';

-- +goose Down
ALTER TABLE hc_sync_base DROP COLUMN removed_at;
