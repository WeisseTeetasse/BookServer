-- +goose Up
-- Copy the Hardcover reading journal again: only its first 100 events were
-- read, and books marked read were copied as pages read. The next refresh
-- starts from the beginning (the place reached is now a setting).
DELETE FROM reading_log WHERE source = 'hardcover';

-- +goose Down
SELECT 1;
