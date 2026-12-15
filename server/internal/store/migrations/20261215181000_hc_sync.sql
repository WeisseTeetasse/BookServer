-- +goose Up
-- Two-way sync of reading data with Hardcover (internal/hardcover/sync.go).
--
-- The sync is a three-way comparison per book and field: the library value
-- (reading_states), the Hardcover value (hc_user_books, the cache) and the
-- value both sides last agreed on (hc_sync_base). Whichever side differs from
-- the agreed value changed; when both did, it is a conflict.

-- Which read on Hardcover we mirror, and the page count of its edition
-- (Hardcover stores progress as pages and computes the percentage).
ALTER TABLE hc_user_books ADD COLUMN read_id INTEGER;
ALTER TABLE hc_user_books ADD COLUMN edition_pages INTEGER;

-- When each reading field last changed in the library, whoever changed it
-- (the API, Kobo sync, ...). Kept by the triggers below, so writers need
-- nothing sync-specific. Used for "newest change wins".
CREATE TABLE reading_changes (
  book_id    INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  field      TEXT NOT NULL,              -- status | progress | rating | started | finished
  changed_at DATETIME NOT NULL,
  PRIMARY KEY (book_id, field)
);

-- The values library and Hardcover last agreed on, per book (library terms;
-- dates as YYYY-MM-DD, progress as whole percent). A row for another
-- hc_book_id than the book's current link counts as no row.
CREATE TABLE hc_sync_base (
  book_id     INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  hc_book_id  INTEGER NOT NULL,
  status      TEXT,                     -- NULL: never agreed; '' agreed on "none"
  progress    TEXT,
  rating      TEXT,
  started_on  TEXT,
  finished_on TEXT,
  synced_at   DATETIME NOT NULL
);

-- Books waiting to be compared and pushed. Filled by the triggers below
-- (library edits, new links) and by the Hardcover refresh; drained by the
-- sync loop. Failed pushes stay with a later next_at (retry with backoff).
CREATE TABLE hc_sync_queue (
  book_id    INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  queued_at  DATETIME NOT NULL,
  next_at    DATETIME NOT NULL,
  attempts   INTEGER NOT NULL DEFAULT 0,
  last_error TEXT
);
CREATE INDEX hc_sync_queue_next ON hc_sync_queue(next_at);

-- What the sync did (and planned, skipped, failed), newest last. Pruned.
CREATE TABLE hc_sync_log (
  id         INTEGER PRIMARY KEY,
  at         DATETIME NOT NULL,
  book_id    INTEGER,
  hc_book_id INTEGER,
  title      TEXT NOT NULL DEFAULT '',
  field      TEXT NOT NULL,              -- status | progress | rating | started | finished | book
  direction  TEXT NOT NULL,              -- toHardcover | fromHardcover | none
  old_value  TEXT,
  new_value  TEXT,
  outcome    TEXT NOT NULL,              -- done | failed | skipped | conflict
  message    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX hc_sync_log_book ON hc_sync_log(book_id);

-- Conflicts waiting for the user (conflict policy "ask"); one review item
-- (kind hardcover.conflict) per book.
CREATE TABLE hc_sync_conflicts (
  book_id      INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  field        TEXT NOT NULL,
  library_value TEXT,
  hardcover_value TEXT,
  detected_at  DATETIME NOT NULL,
  PRIMARY KEY (book_id, field)
);

-- +goose StatementBegin
CREATE TRIGGER reading_states_sync_insert AFTER INSERT ON reading_states
BEGIN
  INSERT INTO reading_changes (book_id, field, changed_at)
    SELECT NEW.book_id, f.field, NEW.updated_at FROM (
      SELECT 'status' AS field WHERE NEW.status IS NOT 'want'
      UNION ALL SELECT 'progress' WHERE NEW.progress IS NOT NULL
      UNION ALL SELECT 'rating' WHERE NEW.rating IS NOT NULL
      UNION ALL SELECT 'started' WHERE NEW.started_at IS NOT NULL
      UNION ALL SELECT 'finished' WHERE NEW.finished_at IS NOT NULL) f WHERE true
    ON CONFLICT (book_id, field) DO UPDATE SET changed_at = excluded.changed_at;
  INSERT INTO hc_sync_queue (book_id, queued_at, next_at)
    SELECT NEW.book_id, NEW.updated_at, NEW.updated_at FROM books
    WHERE id = NEW.book_id AND hardcover_id IS NOT NULL
    ON CONFLICT (book_id) DO UPDATE SET queued_at = excluded.queued_at,
      next_at = min(next_at, excluded.next_at), attempts = 0;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER reading_states_sync_update AFTER UPDATE ON reading_states
WHEN OLD.status IS NOT NEW.status OR OLD.progress IS NOT NEW.progress OR OLD.rating IS NOT NEW.rating
  OR OLD.started_at IS NOT NEW.started_at OR OLD.finished_at IS NOT NEW.finished_at
BEGIN
  INSERT INTO reading_changes (book_id, field, changed_at)
    SELECT NEW.book_id, f.field, NEW.updated_at FROM (
      SELECT 'status' AS field WHERE OLD.status IS NOT NEW.status
      UNION ALL SELECT 'progress' WHERE OLD.progress IS NOT NEW.progress
      UNION ALL SELECT 'rating' WHERE OLD.rating IS NOT NEW.rating
      UNION ALL SELECT 'started' WHERE OLD.started_at IS NOT NEW.started_at
      UNION ALL SELECT 'finished' WHERE OLD.finished_at IS NOT NEW.finished_at) f WHERE true
    ON CONFLICT (book_id, field) DO UPDATE SET changed_at = excluded.changed_at;
  INSERT INTO hc_sync_queue (book_id, queued_at, next_at)
    SELECT NEW.book_id, NEW.updated_at, NEW.updated_at FROM books
    WHERE id = NEW.book_id AND hardcover_id IS NOT NULL
    ON CONFLICT (book_id) DO UPDATE SET queued_at = excluded.queued_at,
      next_at = min(next_at, excluded.next_at), attempts = 0;
END;
-- +goose StatementEnd

-- A book newly linked (or relinked) to Hardcover is compared once.
-- +goose StatementBegin
CREATE TRIGGER books_sync_link AFTER UPDATE OF hardcover_id ON books
WHEN NEW.hardcover_id IS NOT NULL AND OLD.hardcover_id IS NOT NEW.hardcover_id
BEGIN
  INSERT INTO hc_sync_queue (book_id, queued_at, next_at)
    VALUES (NEW.id, strftime('%Y-%m-%d %H:%M:%f', 'now'), strftime('%Y-%m-%d %H:%M:%f', 'now'))
    ON CONFLICT (book_id) DO NOTHING;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER books_sync_link;
DROP TRIGGER reading_states_sync_update;
DROP TRIGGER reading_states_sync_insert;
DROP TABLE hc_sync_conflicts;
DROP TABLE hc_sync_log;
DROP TABLE hc_sync_queue;
DROP TABLE hc_sync_base;
DROP TABLE reading_changes;
ALTER TABLE hc_user_books DROP COLUMN edition_pages;
ALTER TABLE hc_user_books DROP COLUMN read_id;
