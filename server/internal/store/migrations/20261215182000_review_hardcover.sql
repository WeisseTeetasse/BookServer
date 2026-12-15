-- +goose Up
-- Phase 2 review: uncertain Hardcover matches join the shared review queue,
-- and metadata from Hardcover is applied to linked books.

-- Matches waiting for the user that predate the queue.
INSERT INTO review_items (kind, book_id, reason, created_at)
SELECT 'hardcover.match', book_id, CASE state WHEN 'none' THEN 'notFound' ELSE 'uncertain' END, updated_at
FROM hc_matches WHERE state IN ('review', 'none')
ON CONFLICT (kind, book_id) DO NOTHING;

-- What Hardcover changed on a book, so it can go back to the file's own
-- details. A row exists once Hardcover metadata was applied (or the user
-- chose the file's details).
CREATE TABLE book_metadata (
  book_id     INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  source      TEXT NOT NULL CHECK (source IN ('hardcover', 'file')),
  hc_book_id  INTEGER,                 -- the Hardcover book whose details are shown (NULL = the file's)
  file_values TEXT NOT NULL,           -- JSON: the book's details as the file had them
  file_cover  INTEGER NOT NULL DEFAULT 0, -- 1 = covers/<uuid>/file.jpg holds the file's cover
  hc_cover    INTEGER NOT NULL DEFAULT 0, -- 1 = the cover shown is Hardcover's
  applied_at  DATETIME NOT NULL
);

-- +goose Down
DROP TABLE book_metadata;
DELETE FROM review_items WHERE kind = 'hardcover.match';
