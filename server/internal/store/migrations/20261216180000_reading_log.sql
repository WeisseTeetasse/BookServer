-- +goose Up
-- Reading history for the home widgets (stats, streak). feat/widget-home.
--
-- Two kinds of rows:
--  * library: written by the triggers below whenever a book's progress goes
--    forward (from the web UI, a Kobo, or a value taken over from Hardcover)
--    or a Kobo reports more reading minutes. Pages are worked out when
--    reading, from the progress step and the book's page count.
--  * hardcover: copied from the Hardcover reading journal (progress_updated
--    events with page counts), which reaches back before BookServer existed.
-- The same reading often shows up on both sides (a Kobo step is pushed to
-- Hardcover and journaled there); internal/home counts each book and day
-- once, taking the larger side.
CREATE TABLE reading_log (
  id            INTEGER PRIMARY KEY,
  source        TEXT NOT NULL CHECK (source IN ('library', 'hardcover')),
  at            DATETIME NOT NULL,
  day           TEXT,                   -- YYYY-MM-DD as Hardcover dates it; NULL: the local day of `at`
  book_id       INTEGER REFERENCES books(id) ON DELETE CASCADE, -- library rows
  hc_book_id    INTEGER,                -- hardcover rows
  progress_was  REAL,                   -- 0..1, library rows
  progress      REAL,                   -- 0..1, library rows
  pages         INTEGER,                -- pages read in this step, hardcover rows
  minutes       INTEGER,                -- Kobo reading minutes in this step
  hc_journal_id INTEGER UNIQUE
);
CREATE INDEX reading_log_at ON reading_log(at);
CREATE INDEX reading_log_book ON reading_log(book_id);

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
WHEN NEW.progress > COALESCE(OLD.progress, 0)
BEGIN
  INSERT INTO reading_log (source, at, book_id, progress_was, progress)
  VALUES ('library', NEW.updated_at, NEW.book_id, COALESCE(OLD.progress, 0), NEW.progress);
END;
-- +goose StatementEnd

-- Minutes only for later reports: the first report of a book carries all
-- the time spent before BookServer saw it, which belongs to no one day.
-- +goose StatementBegin
CREATE TRIGGER reading_log_kobo_minutes AFTER UPDATE OF spent_minutes ON kobo_reading
WHEN NEW.spent_minutes > COALESCE(OLD.spent_minutes, 0) AND OLD.spent_minutes IS NOT NULL
BEGIN
  INSERT INTO reading_log (source, at, book_id, minutes)
  VALUES ('library', NEW.last_modified, NEW.book_id, NEW.spent_minutes - OLD.spent_minutes);
END;
-- +goose StatementEnd

-- The person's reading goals as Hardcover has them (read only here).
CREATE TABLE hc_goals (
  id           INTEGER PRIMARY KEY,     -- Hardcover goal id
  metric       TEXT NOT NULL,           -- book | page | ...
  goal         INTEGER NOT NULL,
  progress     REAL NOT NULL,
  start_date   TEXT NOT NULL,           -- YYYY-MM-DD
  end_date     TEXT NOT NULL,
  description  TEXT NOT NULL DEFAULT '',
  state        TEXT NOT NULL,           -- active | ...
  archived     INTEGER NOT NULL DEFAULT 0,
  completed_at DATETIME,
  fetched_at   DATETIME NOT NULL
);

-- +goose Down
DROP TABLE hc_goals;
DROP TRIGGER reading_log_kobo_minutes;
DROP TRIGGER reading_log_progress_update;
DROP TRIGGER reading_log_progress_insert;
DROP TABLE reading_log;
