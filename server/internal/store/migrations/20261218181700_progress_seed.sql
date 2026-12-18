-- +goose Up
-- Progress taken over from Hardcover once (owner, 2026-12-18).
--
-- Progress normally comes only from a Kobo. A book that is being read when
-- it is first linked to Hardcover, with no progress here, takes Hardcover's
-- progress once, so a Kobo's first sync opens it near that spot.
--   progress_seed       the value taken over, while it still guards against
--                       lower Kobo reports; cleared once a Kobo passes it or
--                       the status changes.
--   progress_seeded_at  when it was taken over; never cleared, so it is
--                       taken over only once.
ALTER TABLE reading_states ADD COLUMN progress_seed REAL;
ALTER TABLE reading_states ADD COLUMN progress_seeded_at DATETIME;

-- A changed status ends the guard.
-- +goose StatementBegin
CREATE TRIGGER reading_states_seed_status AFTER UPDATE OF status ON reading_states
WHEN OLD.status IS NOT NEW.status AND NEW.progress_seed IS NOT NULL
BEGIN
  UPDATE reading_states SET progress_seed = NULL WHERE book_id = NEW.book_id;
END;
-- +goose StatementEnd

-- Taking over a value is not reading done today: no reading_log row for it.
DROP TRIGGER reading_log_progress_update;
-- +goose StatementBegin
CREATE TRIGGER reading_log_progress_update AFTER UPDATE OF progress ON reading_states
WHEN NEW.progress > COALESCE(OLD.progress, 0) AND NEW.progress_seeded_at IS OLD.progress_seeded_at
BEGIN
  INSERT INTO reading_log (source, at, book_id, progress_was, progress)
  VALUES ('library', NEW.updated_at, NEW.book_id, COALESCE(OLD.progress, 0), NEW.progress);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER reading_log_progress_update;
-- +goose StatementBegin
CREATE TRIGGER reading_log_progress_update AFTER UPDATE OF progress ON reading_states
WHEN NEW.progress > COALESCE(OLD.progress, 0)
BEGIN
  INSERT INTO reading_log (source, at, book_id, progress_was, progress)
  VALUES ('library', NEW.updated_at, NEW.book_id, COALESCE(OLD.progress, 0), NEW.progress);
END;
-- +goose StatementEnd
DROP TRIGGER reading_states_seed_status;
ALTER TABLE reading_states DROP COLUMN progress_seeded_at;
ALTER TABLE reading_states DROP COLUMN progress_seed;
