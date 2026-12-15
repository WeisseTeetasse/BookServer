-- +goose Up
-- One queue for everything that waits for the user's decision, whatever
-- produced it (import duplicates, uncertain Hardcover matches, ...). Each
-- kind keeps its details in its own tables; an item only says which book
-- it is about. A resolved item is deleted.
CREATE TABLE review_items (
  id            INTEGER PRIMARY KEY,
  kind          TEXT NOT NULL,             -- duplicate | hardcover.match | ...
  book_id       INTEGER NOT NULL REFERENCES books(id) ON DELETE CASCADE,
  other_book_id INTEGER REFERENCES books(id) ON DELETE CASCADE, -- duplicate: the book already there
  reason        TEXT NOT NULL DEFAULT '',  -- duplicate: sameIsbn | sameTitleAuthor
  created_at    DATETIME NOT NULL,
  UNIQUE (kind, book_id)
);
CREATE INDEX review_items_created ON review_items(created_at, id);
CREATE INDEX review_items_other ON review_items(other_book_id);

-- +goose Down
DROP TABLE review_items;
