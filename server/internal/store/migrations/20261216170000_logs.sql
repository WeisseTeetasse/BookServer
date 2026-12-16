-- +goose Up
-- The server log as the app shows it (journald gets the same lines). Kept 14
-- days. No foreign keys: entries outlive the books and jobs they mention.
CREATE TABLE log_entries (
  id       INTEGER PRIMARY KEY,
  at       DATETIME NOT NULL,
  level    INTEGER NOT NULL,           -- slog level: -4 debug, 0 info, 4 warn, 8 error
  area     TEXT NOT NULL,              -- import, kobo, hardcover, ... (see internal/logs)
  code     TEXT NOT NULL DEFAULT '',   -- e.g. IMP-110, names the place in the code
  message  TEXT NOT NULL,              -- readable sentence
  book_id  INTEGER,
  job_id   INTEGER,
  details  TEXT NOT NULL DEFAULT '{}'  -- JSON object of text values
);
CREATE INDEX log_entries_at ON log_entries(at);
CREATE INDEX log_entries_book ON log_entries(book_id) WHERE book_id IS NOT NULL;
CREATE INDEX log_entries_job ON log_entries(job_id) WHERE job_id IS NOT NULL;

-- +goose Down
DROP TABLE log_entries;
