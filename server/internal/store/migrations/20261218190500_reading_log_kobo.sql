-- +goose Up
-- Pages read come only from a Kobo's own progress steps (owner, 2026-12-18).
--
-- The progress triggers on reading_states also logged a step when a book
-- was marked read (progress jumps to 100 %) or a value was taken over from
-- Hardcover, so marking 40 books read counted as thousands of pages read
-- today. Steps now come from kobo_reading: a later Kobo report with a
-- higher progress_percent than the one before. The first report of a book
-- carries everything read before BookServer saw it and is not a step.
DROP TRIGGER reading_log_progress_insert;
DROP TRIGGER reading_log_progress_update;
DELETE FROM reading_log WHERE source = 'library' AND progress IS NOT NULL;

-- +goose StatementBegin
CREATE TRIGGER reading_log_kobo_progress AFTER UPDATE OF progress_percent ON kobo_reading
WHEN OLD.progress_percent IS NOT NULL AND NEW.progress_percent > OLD.progress_percent
BEGIN
  INSERT INTO reading_log (source, at, book_id, progress_was, progress)
  VALUES ('library', NEW.last_modified, NEW.book_id, MIN(OLD.progress_percent, 100) / 100.0, MIN(NEW.progress_percent, 100) / 100.0);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER reading_log_kobo_progress;
-- +goose StatementBegin
CREATE TRIGGER reading_log_progress_insert AFTER INSERT ON reading_states
WHEN NEW.progress > 0
BEGIN
  INSERT INTO reading_log (source, at, book_id, progress_was, progress)
  VALUES ('library', NEW.updated_at, NEW.book_id, 0, NEW.progress);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER reading_log_progress_update AFTER UPDATE OF progress ON reading_states
WHEN NEW.progress > COALESCE(OLD.progress, 0) AND NEW.progress_seeded_at IS OLD.progress_seeded_at
BEGIN
  INSERT INTO reading_log (source, at, book_id, progress_was, progress)
  VALUES ('library', NEW.updated_at, NEW.book_id, COALESCE(OLD.progress, 0), NEW.progress);
END;
-- +goose StatementEnd
