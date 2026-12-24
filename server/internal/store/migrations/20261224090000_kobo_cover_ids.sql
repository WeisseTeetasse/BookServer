-- +goose Up
-- The id (CoverImageId) under which each Kobo has a book's cover. It stays
-- until the picture changes: a Kobo keeps cover files by id, and a new id
-- leaves it without one (internal/kobo/covers.go). Until now a missing cover
-- was offered under a new id each time, "-<attempt>" at the end; attempt now
-- counts the requests to fetch it under the id it has, and starts over.
ALTER TABLE kobo_device_covers ADD COLUMN image_id TEXT NOT NULL DEFAULT '';
UPDATE kobo_device_covers SET image_id = book_uuid || '-' || cover_version || CASE WHEN attempt > 0 THEN '-' || attempt ELSE '' END;
UPDATE kobo_device_covers SET attempt = 0 WHERE fetched = 0;

-- +goose Down
ALTER TABLE kobo_device_covers DROP COLUMN image_id;
