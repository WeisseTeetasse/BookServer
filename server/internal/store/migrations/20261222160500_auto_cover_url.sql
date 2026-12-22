-- +goose Up
-- The linked book's main Hardcover picture the automatic cover was last
-- decided with: shown (hc_cover = 1), or turned down for the file's better
-- one (hc_cover = 0). When Hardcover shows another picture for the book, the
-- cover is worked out again. NULL: not known, or not the automatic cover.
ALTER TABLE book_metadata ADD COLUMN auto_cover_url TEXT;

-- Known only while Hardcover's details were not fetched again since they were
-- applied; for the others the picture is fetched once and compared.
UPDATE book_metadata SET auto_cover_url = (
  SELECT h.image_url FROM hc_books h WHERE h.id = book_metadata.hc_book_id AND h.fetched_at <= book_metadata.applied_at)
WHERE hc_cover = 1 AND cover_url IS NULL;

-- An ISBN found inside the book after its file's details were kept was
-- missing from them, and lost when they were applied again.
UPDATE book_metadata SET file_values = (
  SELECT json_set(book_metadata.file_values, '$.isbn', b.isbn) FROM books b WHERE b.id = book_metadata.book_id)
WHERE json_valid(file_values) AND COALESCE(json_extract(file_values, '$.isbn'), '') = ''
  AND EXISTS (SELECT 1 FROM books b WHERE b.id = book_metadata.book_id AND b.isbn != '')
  AND NOT EXISTS (SELECT 1 FROM book_edits e WHERE e.book_id = book_metadata.book_id
    AND json_extract(e.edits, '$.isbn') IS NOT NULL);

-- +goose Down
ALTER TABLE book_metadata DROP COLUMN auto_cover_url;
