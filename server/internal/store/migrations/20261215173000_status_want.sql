-- +goose Up
-- "unread" and "want" were the same thing: a book in the library you have
-- not started is a book you want to read (that is also how Hardcover sees
-- it). Four statuses remain: want, reading, read, dnf. A book without a
-- reading_states row is "want".
UPDATE reading_states SET status = 'want', progress = NULL WHERE status = 'unread';
CREATE TABLE reading_states_new (
  book_id     INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  status      TEXT NOT NULL DEFAULT 'want'
              CHECK (status IN ('want', 'reading', 'read', 'dnf')),
  progress    REAL,
  rating      REAL,
  started_at  DATETIME,
  finished_at DATETIME,
  updated_at  DATETIME NOT NULL
);
INSERT INTO reading_states_new SELECT book_id, status, progress, rating, started_at, finished_at, updated_at FROM reading_states;
DROP TABLE reading_states;
ALTER TABLE reading_states_new RENAME TO reading_states;
CREATE INDEX reading_states_status ON reading_states(status);

-- +goose Down
CREATE TABLE reading_states_old (
  book_id     INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  status      TEXT NOT NULL DEFAULT 'unread'
              CHECK (status IN ('unread', 'want', 'reading', 'read', 'dnf')),
  progress    REAL,
  rating      REAL,
  started_at  DATETIME,
  finished_at DATETIME,
  updated_at  DATETIME NOT NULL
);
INSERT INTO reading_states_old SELECT book_id, status, progress, rating, started_at, finished_at, updated_at FROM reading_states;
DROP TABLE reading_states;
ALTER TABLE reading_states_old RENAME TO reading_states;
CREATE INDEX reading_states_status ON reading_states(status);
