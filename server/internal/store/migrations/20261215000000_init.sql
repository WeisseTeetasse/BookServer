-- +goose Up
-- Core schema. Single user: per-reader data (reading_states, shelves, prefs)
-- has no user column.
--
-- Times are stored as DATETIME text in UTC. Paths in book_files are relative
-- to the data directory, so the data folder can move as a whole.

CREATE TABLE series (
  id           INTEGER PRIMARY KEY,
  name         TEXT NOT NULL COLLATE NOCASE UNIQUE,
  sort_name    TEXT NOT NULL,
  hardcover_id INTEGER
);

CREATE TABLE authors (
  id           INTEGER PRIMARY KEY,
  name         TEXT NOT NULL COLLATE NOCASE UNIQUE,
  sort_name    TEXT NOT NULL,              -- "Le Guin, Ursula K."
  hardcover_id INTEGER
);

CREATE TABLE books (
  id             INTEGER PRIMARY KEY,
  uuid           TEXT NOT NULL UNIQUE,     -- stable id for Kobo sync and file names
  title          TEXT NOT NULL,
  sort_title     TEXT NOT NULL,            -- "Left Hand of Darkness, The"
  subtitle       TEXT,
  description    TEXT,
  language       TEXT,
  publisher      TEXT,
  published_date TEXT,                     -- YYYY, YYYY-MM or YYYY-MM-DD
  isbn           TEXT,
  page_count     INTEGER,
  hardcover_id   INTEGER,
  series_id      INTEGER REFERENCES series(id) ON DELETE SET NULL,
  series_index   REAL,
  cover_version  INTEGER NOT NULL DEFAULT 0, -- 0 = no cover; bumped on change (cache busting)
  cover_color    TEXT,                     -- #rrggbb
  added_at       DATETIME NOT NULL,
  updated_at     DATETIME NOT NULL
);
CREATE INDEX books_added_at   ON books(added_at);
CREATE INDEX books_sort_title ON books(sort_title);
CREATE INDEX books_series     ON books(series_id, series_index);
CREATE INDEX books_isbn       ON books(isbn);
CREATE INDEX books_hardcover  ON books(hardcover_id);

CREATE TABLE book_authors (
  book_id   INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  author_id INTEGER NOT NULL REFERENCES authors(id) ON DELETE CASCADE,
  position  INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (book_id, author_id)
);
CREATE INDEX book_authors_author ON book_authors(author_id);

CREATE TABLE tags (
  id   INTEGER PRIMARY KEY,
  name TEXT NOT NULL COLLATE NOCASE UNIQUE
);

CREATE TABLE book_tags (
  book_id INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  tag_id  INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
  PRIMARY KEY (book_id, tag_id)
);
CREATE INDEX book_tags_tag ON book_tags(tag_id);

CREATE TABLE book_files (
  id         INTEGER PRIMARY KEY,
  book_id    INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  format     TEXT NOT NULL CHECK (format IN ('epub', 'kepub')),
  path       TEXT NOT NULL,                -- relative to the data directory
  size       INTEGER NOT NULL,
  sha256     TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  UNIQUE (book_id, format)
);
CREATE INDEX book_files_sha256 ON book_files(sha256);

-- One row per book once it has any reading data.
CREATE TABLE reading_states (
  book_id     INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  status      TEXT NOT NULL DEFAULT 'unread'
              CHECK (status IN ('unread', 'want', 'reading', 'read', 'dnf')),
  progress    REAL,                        -- 0..1
  rating      REAL,                        -- 0..5, half steps
  started_at  DATETIME,
  finished_at DATETIME,
  updated_at  DATETIME NOT NULL
);
CREATE INDEX reading_states_status ON reading_states(status);

CREATE TABLE shelves (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL,
  kind       TEXT NOT NULL CHECK (kind IN ('manual', 'smart')),
  filter     TEXT,                         -- JSON, smart shelves only
  position   INTEGER NOT NULL DEFAULT 0,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL
);

CREATE TABLE shelf_books (
  shelf_id INTEGER NOT NULL REFERENCES shelves(id) ON DELETE CASCADE,
  book_id  INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  position INTEGER NOT NULL DEFAULT 0,
  added_at DATETIME NOT NULL,
  PRIMARY KEY (shelf_id, book_id)
);
CREATE INDEX shelf_books_book ON shelf_books(book_id);

-- Server-side settings (e.g. Hardcover token). Owned by the server.
CREATE TABLE settings (
  key        TEXT PRIMARY KEY,
  value      TEXT NOT NULL,
  updated_at DATETIME NOT NULL
);

-- Opaque JSON a UI stores for itself (layouts, view options).
CREATE TABLE prefs (
  key        TEXT PRIMARY KEY,
  value      TEXT NOT NULL,                -- JSON
  updated_at DATETIME NOT NULL
);

CREATE TABLE jobs (
  id          INTEGER PRIMARY KEY,
  kind        TEXT NOT NULL,
  title       TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'queued'
              CHECK (status IN ('queued', 'running', 'done', 'failed', 'canceled')),
  params      TEXT NOT NULL DEFAULT '{}',  -- JSON
  result      TEXT,                        -- JSON
  error       TEXT,
  progress    REAL NOT NULL DEFAULT 0,
  message     TEXT NOT NULL DEFAULT '',
  created_at  DATETIME NOT NULL,
  started_at  DATETIME,
  finished_at DATETIME
);
CREATE INDEX jobs_status ON jobs(status, id);

-- +goose Down
DROP TABLE jobs;
DROP TABLE prefs;
DROP TABLE settings;
DROP TABLE shelf_books;
DROP TABLE shelves;
DROP TABLE reading_states;
DROP TABLE book_files;
DROP TABLE book_tags;
DROP TABLE tags;
DROP TABLE book_authors;
DROP TABLE books;
DROP TABLE authors;
DROP TABLE series;
