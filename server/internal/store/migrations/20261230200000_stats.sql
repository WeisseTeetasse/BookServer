-- +goose Up
-- The Stats pages.

-- Genres and moods as Hardcover's readers tag the book, most used first
-- (JSON arrays of names). NULL: not asked yet.
ALTER TABLE hc_books ADD COLUMN genres TEXT;
ALTER TABLE hc_books ADD COLUMN moods TEXT;

-- The edition of the latest read is an audiobook.
ALTER TABLE hc_user_books ADD COLUMN audio INTEGER NOT NULL DEFAULT 0;

-- What the owner said about a book: listened to (1) or read (0). Books without
-- a row are judged by the server (internal/home/library.go). A book is found
-- by either id: many read books are only on Hardcover.
CREATE TABLE listened_books (
  id         INTEGER PRIMARY KEY,
  book_id    INTEGER UNIQUE REFERENCES books(id) ON DELETE SET NULL,
  hc_book_id INTEGER UNIQUE,
  listened   INTEGER NOT NULL,
  updated_at DATETIME NOT NULL
);

-- Reading sessions from a Kobo's own database (KoboReader.sqlite), for the
-- times of day. The sync never brings them. Unix seconds.
CREATE TABLE kobo_sessions (
  volume     TEXT NOT NULL,     -- the Kobo's id of the book
  started_at INTEGER NOT NULL,
  ended_at   INTEGER NOT NULL,
  PRIMARY KEY (volume, started_at)
) WITHOUT ROWID;

-- +goose Down
DROP TABLE kobo_sessions;
DROP TABLE listened_books;
ALTER TABLE hc_user_books DROP COLUMN audio;
ALTER TABLE hc_books DROP COLUMN moods;
ALTER TABLE hc_books DROP COLUMN genres;
