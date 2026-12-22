-- +goose Up
-- Looking into a book on the Kobo is not reading it (owner, 2026-12-22).
--
-- Time spent on a Kobo in a book that is not being read here (Want to read,
-- Read, DNF) is held in kobo_looks and counts nowhere. It moves to
-- reading_log once the book is being read (store/looks.go).
CREATE TABLE kobo_looks (
  id           INTEGER PRIMARY KEY,
  book_id      INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  at           DATETIME NOT NULL,          -- the Kobo's time of the report
  minutes      INTEGER NOT NULL DEFAULT 0, -- since the report before
  progress_was REAL,                       -- 0..1, where the Kobo was before
  progress     REAL                        -- 0..1, where it is now
);
CREATE INDEX kobo_looks_book ON kobo_looks(book_id, at);

-- The part of spent_minutes that were only looks: the Kobo's running total
-- has them, the figures shown here do not.
ALTER TABLE kobo_reading ADD COLUMN look_minutes INTEGER NOT NULL DEFAULT 0;

-- When the Kobo last went to Reading in a book, by the server's clock. If that
-- was after the book got its status here, the Kobo is ahead of the library: a
-- Read from before is not sent to it as Finished, which would close the book
-- under the reader's hands, and the Kobo keeps its place.
ALTER TABLE kobo_device_books ADD COLUMN opened_at DATETIME;
ALTER TABLE kobo_sync_pending ADD COLUMN opened_at DATETIME; -- opened before a sync confirmed the entry

-- 1: the pages of this step are worked out from its minutes, because the
-- position jumped. Hardcover's journal only knows the jump.
ALTER TABLE reading_log ADD COLUMN estimated INTEGER NOT NULL DEFAULT 0;

-- As before (20261219220000), but only for a book that is being read.
DROP TRIGGER reading_log_kobo_progress;
-- +goose StatementBegin
CREATE TRIGGER reading_log_kobo_progress AFTER UPDATE OF progress_percent ON kobo_reading
WHEN OLD.progress_percent IS NOT NULL AND NEW.progress_percent > OLD.progress_percent
  AND (SELECT status FROM reading_states WHERE book_id = NEW.book_id) = 'reading'
BEGIN
  INSERT INTO reading_log (source, at, book_id, progress_was, progress)
  SELECT 'library', NEW.last_modified, NEW.book_id, was, now FROM (
    SELECT MIN(NEW.progress_percent, 100) / 100.0 AS now, MAX(
      MIN(OLD.progress_percent, 100) / 100.0,
      COALESCE((SELECT progress_seed FROM reading_states WHERE book_id = NEW.book_id), 0),
      COALESCE((SELECT MAX(l.progress) FROM reading_log l WHERE l.book_id = NEW.book_id AND l.source = 'library'
        AND l.at >= COALESCE((SELECT started_at FROM reading_states WHERE book_id = NEW.book_id), '')), 0)
    ) AS was)
  WHERE now > was;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER reading_log_kobo_progress;
-- +goose StatementBegin
CREATE TRIGGER reading_log_kobo_progress AFTER UPDATE OF progress_percent ON kobo_reading
WHEN OLD.progress_percent IS NOT NULL AND NEW.progress_percent > OLD.progress_percent
BEGIN
  INSERT INTO reading_log (source, at, book_id, progress_was, progress)
  SELECT 'library', NEW.last_modified, NEW.book_id, was, now FROM (
    SELECT MIN(NEW.progress_percent, 100) / 100.0 AS now, MAX(
      MIN(OLD.progress_percent, 100) / 100.0,
      COALESCE((SELECT progress_seed FROM reading_states WHERE book_id = NEW.book_id), 0),
      COALESCE((SELECT MAX(l.progress) FROM reading_log l WHERE l.book_id = NEW.book_id AND l.source = 'library'
        AND l.at >= COALESCE((SELECT started_at FROM reading_states WHERE book_id = NEW.book_id), '')), 0)
    ) AS was)
  WHERE now > was;
END;
-- +goose StatementEnd
ALTER TABLE reading_log DROP COLUMN estimated;
ALTER TABLE kobo_sync_pending DROP COLUMN opened_at;
ALTER TABLE kobo_device_books DROP COLUMN opened_at;
ALTER TABLE kobo_reading DROP COLUMN look_minutes;
DROP TABLE kobo_looks;
