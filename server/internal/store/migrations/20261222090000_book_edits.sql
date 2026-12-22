-- +goose Up
-- Details the owner set by hand. They lie on top of the file's and
-- Hardcover's details (internal/hardcover/edits.go), so neither a sync nor
-- another edition's file overwrites them.
CREATE TABLE book_edits (
  book_id    INTEGER PRIMARY KEY REFERENCES books(id) ON DELETE CASCADE,
  edits      TEXT NOT NULL,        -- JSON: only the fields set by hand, and the cover chosen
  updated_at DATETIME NOT NULL
);

-- The Hardcover picture chosen by hand that is shown now (NULL: the cover
-- shown is the file's or, with hc_cover = 1, the linked book's main one).
ALTER TABLE book_metadata ADD COLUMN cover_url TEXT;

-- Language, publisher and ISBN can be edited too, so the file's own values
-- join the others. Nothing changed these three columns until now.
UPDATE book_metadata
SET file_values = (SELECT json_set(book_metadata.file_values,
    '$.language', COALESCE(b.language, ''), '$.publisher', COALESCE(b.publisher, ''), '$.isbn', COALESCE(b.isbn, ''))
  FROM books b WHERE b.id = book_metadata.book_id)
WHERE json_valid(file_values) AND EXISTS (SELECT 1 FROM books b WHERE b.id = book_metadata.book_id);

-- +goose Down
UPDATE book_metadata SET file_values = json_remove(file_values, '$.language', '$.publisher', '$.isbn') WHERE json_valid(file_values);
ALTER TABLE book_metadata DROP COLUMN cover_url;
DROP TABLE book_edits;
