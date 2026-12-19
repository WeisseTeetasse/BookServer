-- +goose Up
-- The owner's own rating prompt and review text (owner, 2026-12-19).
--
-- A book finished on a Kobo leaves a review item of kind reading.rate. The
-- answer's stars go into reading_states.rating; its text is kept here until
-- Hardcover has it (and afterwards, as our own copy).
--   hc_text  the review Hardcover had when this one was written: what it may
--            replace. Anything else there means it was changed on Hardcover.
--   state    pending   waits to be sent
--            sent      Hardcover has it (shown from hc_user_books from then on)
--            conflict  Hardcover's review changed meanwhile; the owner decides
CREATE TABLE own_reviews (
  book_id    INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  body       TEXT NOT NULL,
  spoilers   INTEGER NOT NULL DEFAULT 0,
  hc_text    TEXT NOT NULL DEFAULT '',
  state      TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'sent', 'conflict')),
  written_at DATETIME NOT NULL,
  sent_at    DATETIME
);

-- A review waiting to be sent queues its book, like a changed reading state.
-- +goose StatementBegin
CREATE TRIGGER own_reviews_sync_insert AFTER INSERT ON own_reviews WHEN NEW.state = 'pending'
BEGIN
  INSERT INTO hc_sync_queue (book_id, queued_at, next_at)
    SELECT NEW.book_id, NEW.written_at, NEW.written_at FROM books
    WHERE id = NEW.book_id AND hardcover_id IS NOT NULL
    ON CONFLICT (book_id) DO UPDATE SET queued_at = excluded.queued_at,
      next_at = min(next_at, excluded.next_at), attempts = 0;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER own_reviews_sync_update AFTER UPDATE ON own_reviews WHEN NEW.state = 'pending'
BEGIN
  INSERT INTO hc_sync_queue (book_id, queued_at, next_at)
    SELECT NEW.book_id, NEW.written_at, NEW.written_at FROM books
    WHERE id = NEW.book_id AND hardcover_id IS NOT NULL
    ON CONFLICT (book_id) DO UPDATE SET queued_at = excluded.queued_at,
      next_at = min(next_at, excluded.next_at), attempts = 0;
END;
-- +goose StatementEnd

-- +goose Down
DELETE FROM review_items WHERE kind = 'reading.rate';
DROP TRIGGER own_reviews_sync_update;
DROP TRIGGER own_reviews_sync_insert;
DROP TABLE own_reviews;
