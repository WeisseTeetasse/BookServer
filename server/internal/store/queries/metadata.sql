-- Hardcover metadata on library books (internal/hardcover/apply.go).

-- name: GetBookMetadata :one
SELECT * FROM book_metadata WHERE book_id = ?;

-- name: UpsertBookMetadata :exec
INSERT INTO book_metadata (book_id, source, hc_book_id, file_values, file_cover, hc_cover, applied_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (book_id) DO UPDATE SET
  source = excluded.source, hc_book_id = excluded.hc_book_id, file_values = excluded.file_values,
  file_cover = excluded.file_cover, hc_cover = excluded.hc_cover, applied_at = excluded.applied_at;

-- name: SetBookMetadataSource :execrows
UPDATE book_metadata SET source = ? WHERE book_id = ?;

-- name: DeleteBookMetadata :exec
DELETE FROM book_metadata WHERE book_id = ?;

-- name: BookForMetadata :one
SELECT id, uuid, title, sort_title, subtitle, description, language, published_date, page_count,
       hardcover_id, series_id, series_index, cover_version, cover_color
FROM books WHERE id = ?;

-- name: SeriesName :one
SELECT name FROM series WHERE id = ?;

-- name: UpdateBookDetails :exec
UPDATE books SET title = ?, sort_title = ?, subtitle = ?, description = ?, published_date = ?,
                 page_count = ?, series_id = ?, series_index = ?, updated_at = ?
WHERE id = ?;

-- name: ClearBookAuthors :exec
DELETE FROM book_authors WHERE book_id = ?;

-- name: SetBookCover :exec
-- A new version the book never had (cover_serial survives a removal), so
-- the immutable cover URL never points at an older picture.
UPDATE books SET cover_version = MAX(cover_version, cover_serial) + 1, cover_serial = MAX(cover_version, cover_serial) + 1,
  cover_color = ?, updated_at = ? WHERE id = ?;

-- name: BooksNeedingMetadata :many
-- Linked books whose Hardcover details were never applied (or belong to
-- another Hardcover book), and unlinked books still showing Hardcover's.
SELECT b.id FROM books b LEFT JOIN book_metadata m ON m.book_id = b.id
WHERE (b.hardcover_id IS NOT NULL AND (m.book_id IS NULL OR (m.source = 'hardcover' AND m.hc_book_id IS NOT b.hardcover_id)))
   OR (m.hc_book_id IS NOT NULL AND (b.hardcover_id IS NULL OR m.source = 'file'))
ORDER BY b.id;

-- name: LinkedBookIDs :many
SELECT id FROM books WHERE hardcover_id IS NOT NULL ORDER BY id;

-- name: RemoveBookCover :exec
UPDATE books SET cover_serial = MAX(cover_version, cover_serial), cover_version = 0, cover_color = NULL, updated_at = ? WHERE id = ?;
