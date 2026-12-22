-- +goose Up
-- The web reader (feat/reader): its reading time, the places it and the Kobos
-- reported, and highlights made in it.

-- The web reader's minutes of a book, beside the Kobo's in spent_minutes.
ALTER TABLE kobo_reading ADD COLUMN web_minutes INTEGER NOT NULL DEFAULT 0;

ALTER TABLE annotations ADD COLUMN source TEXT NOT NULL DEFAULT 'kobo'
  CHECK (source IN ('kobo', 'web'));

CREATE TABLE web_reading_sessions (
  id             TEXT PRIMARY KEY,           -- made by the reader window
  book_id        INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  started_at     DATETIME NOT NULL,
  last_at        DATETIME NOT NULL,
  seconds        INTEGER NOT NULL DEFAULT 0,
  lookup_seconds INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX web_reading_sessions_book ON web_reading_sessions(book_id);

CREATE TABLE reading_places (                -- the last place each source reported
  book_id    INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  source_key INTEGER NOT NULL,               -- kobo_devices.id; -1: the web reader
  file       TEXT NOT NULL,
  span       TEXT NOT NULL,                  -- '' in a chapter without sentence spans
  share      REAL,                           -- then: how far into the chapter, 0 to 1
  percent    REAL,                           -- of the book, 0 to 100 as the Kobo counts
  at         DATETIME NOT NULL,
  offered    INTEGER NOT NULL DEFAULT 0,     -- 1: lost to a newer place, but further ahead
  PRIMARY KEY (book_id, source_key)
);

-- +goose Down
DROP TABLE reading_places;
DROP TABLE web_reading_sessions;
ALTER TABLE annotations DROP COLUMN source;
ALTER TABLE kobo_reading DROP COLUMN web_minutes;
