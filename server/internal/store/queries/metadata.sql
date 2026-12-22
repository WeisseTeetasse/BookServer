-- Hardcover metadata on library books (internal/hardcover/apply.go).

-- name: GetBookMetadata :one
SELECT * FROM book_metadata WHERE book_id = ?;

-- name: UpsertBookMetadata :exec
INSERT INTO book_metadata (book_id, source, hc_book_id, file_values, file_cover, hc_cover, cover_url, auto_cover_url, applied_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (book_id) DO UPDATE SET
  source = excluded.source, hc_book_id = excluded.hc_book_id, file_values = excluded.file_values,
  file_cover = excluded.file_cover, hc_cover = excluded.hc_cover,
  cover_url = excluded.cover_url, auto_cover_url = excluded.auto_cover_url, applied_at = excluded.applied_at;

-- name: SetBookMetadataSource :execrows
UPDATE book_metadata SET source = ? WHERE book_id = ?;

-- name: DeleteBookMetadata :exec
DELETE FROM book_metadata WHERE book_id = ?;

-- name: BookForMetadata :one
SELECT id, uuid, title, sort_title, subtitle, description, language, published_date, page_count,
       hardcover_id, series_id, series_index, cover_version, cover_color, publisher, isbn
FROM books WHERE id = ?;

-- name: SeriesName :one
SELECT name FROM series WHERE id = ?;

-- name: UpdateBookDetails :exec
UPDATE books SET title = ?, sort_title = ?, subtitle = ?, description = ?, published_date = ?,
                 page_count = ?, series_id = ?, series_index = ?, language = ?, publisher = ?, isbn = ?, updated_at = ?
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

-- name: BooksWithOldCover :many
-- Linked books whose automatic cover was decided with another picture than
-- the one Hardcover shows now (coverOutdated in apply.go is the same rule).
SELECT m.book_id FROM book_metadata m
JOIN books b ON b.id = m.book_id AND b.hardcover_id = m.hc_book_id
JOIN hc_books h ON h.id = m.hc_book_id
WHERE m.source = 'hardcover' AND h.image_url != '' AND m.auto_cover_url IS NOT h.image_url
  AND ((m.hc_cover = 1 AND m.cover_url IS NULL) OR m.auto_cover_url IS NOT NULL)
ORDER BY m.book_id;

-- name: SetBookFileValues :exec
UPDATE book_metadata SET file_values = ? WHERE book_id = ?;

-- name: LinkedBookIDs :many
SELECT id FROM books WHERE hardcover_id IS NOT NULL ORDER BY id;

-- name: RemoveBookCover :exec
UPDATE books SET cover_serial = MAX(cover_version, cover_serial), cover_version = 0, cover_color = NULL, updated_at = ? WHERE id = ?;

-- name: GetBookEdits :one
SELECT edits FROM book_edits WHERE book_id = ?;

-- name: PutBookEdits :exec
INSERT INTO book_edits (book_id, edits, updated_at) VALUES (?, ?, ?)
ON CONFLICT (book_id) DO UPDATE SET edits = excluded.edits, updated_at = excluded.updated_at;

-- name: DeleteBookEdits :exec
DELETE FROM book_edits WHERE book_id = ?;

-- name: SpellAuthor :exec
-- Names are unique whatever their case, so a corrected spelling ("le guin"
-- -> "Le Guin") is written onto the author there is.
UPDATE authors SET name = ?1, sort_name = ?2 WHERE name = ?1 AND name <> ?1 COLLATE BINARY;

-- name: SpellSeries :exec
UPDATE series SET name = ?1, sort_name = ?2 WHERE name = ?1 AND name <> ?1 COLLATE BINARY;
