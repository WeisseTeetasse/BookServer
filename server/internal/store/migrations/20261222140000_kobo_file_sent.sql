-- +goose Up
-- Which file a Kobo was sent with a book. A changed file and changed details
-- go to it in different messages (internal/kobo/sync.go), and version covers
-- both. NULL = not known: treated as changed.
ALTER TABLE kobo_device_books ADD COLUMN file_sha256 TEXT;
ALTER TABLE kobo_sync_pending ADD COLUMN file_sha256 TEXT;

-- Replacing a book's file always gives it a new created_at, so a file older
-- than what the Kobo was sent last is the one it was sent.
UPDATE kobo_device_books SET file_sha256 = (
  SELECT f.sha256 FROM book_files f JOIN books b ON b.id = f.book_id
  WHERE b.uuid = kobo_device_books.book_uuid AND f.created_at <= kobo_device_books.synced_at
  ORDER BY f.format = 'kepub' DESC LIMIT 1);
UPDATE kobo_sync_pending SET file_sha256 = (
  SELECT f.sha256 FROM book_files f JOIN books b ON b.id = f.book_id
  WHERE b.uuid = kobo_sync_pending.item AND f.created_at <= kobo_sync_pending.sent_at
  ORDER BY f.format = 'kepub' DESC LIMIT 1)
WHERE kind = 'book' AND op = 'put';

-- +goose Down
ALTER TABLE kobo_sync_pending DROP COLUMN file_sha256;
ALTER TABLE kobo_device_books DROP COLUMN file_sha256;
