-- +goose Up
-- Pages are read once (owner, 2026-12-19). A Kobo opened a book at its
-- start, at 1 %, though 83 % had been taken over from Hardcover; moving it
-- back to 89 % by hand logged 88 % of the book as read that day.
--
-- A step now starts at the furthest of: the Kobo's last report, the progress
-- taken over from Hardcover (reading_states.progress_seed), and the steps
-- logged since this reading of the book began (started_at; a reread counts
-- anew). Going back and returning there is no step.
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

-- +goose Down
DROP TRIGGER reading_log_kobo_progress;
-- +goose StatementBegin
CREATE TRIGGER reading_log_kobo_progress AFTER UPDATE OF progress_percent ON kobo_reading
WHEN OLD.progress_percent IS NOT NULL AND NEW.progress_percent > OLD.progress_percent
BEGIN
  INSERT INTO reading_log (source, at, book_id, progress_was, progress)
  VALUES ('library', NEW.last_modified, NEW.book_id, MIN(OLD.progress_percent, 100) / 100.0, MIN(NEW.progress_percent, 100) / 100.0);
END;
-- +goose StatementEnd
