-- +goose Up
-- Every Kobo gets every book (owner's rule, 2026-12-17): the per-device
-- shelf choice is gone. A device that was limited to some shelves gets
-- every book on its next sync. kobo_devices.only_shelves stays (unused,
-- always NULL): dropping it would mean rebuilding a table other tables
-- point at.
UPDATE kobo_devices SET only_shelves = NULL;

-- +goose Down
SELECT 1;
