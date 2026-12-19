-- +goose Up
-- Which large covers each Kobo fetched (owner, 2026-12-19).
--
-- A Kobo fetches a book's large cover once, when the book is new to it or is
-- downloaded, and keeps it under the cover's id (CoverImageId). If that fails
-- it never asks again and loads the small cover anew on every page. So the
-- server remembers what was offered and fetched, and offers a missing one
-- again under a new id (internal/kobo/covers.go).
--
-- No row: sent before this table existed, taken as fetched. No foreign key to
-- books, as in kobo_device_books.
CREATE TABLE kobo_device_covers (
  device_id     INTEGER NOT NULL REFERENCES kobo_devices(id) ON DELETE CASCADE,
  book_uuid     TEXT NOT NULL,
  cover_version INTEGER NOT NULL,            -- books.cover_version offered
  attempt       INTEGER NOT NULL DEFAULT 0,  -- times it was offered again
  fetched       INTEGER NOT NULL DEFAULT 0,
  offered_at    DATETIME NOT NULL,
  PRIMARY KEY (device_id, book_uuid)
);

-- +goose Down
DROP TABLE kobo_device_covers;
