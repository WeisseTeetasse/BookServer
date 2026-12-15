-- Simple book queries. The filtered/sorted list is built in Go (store/books.go)
-- because its WHERE and ORDER BY are dynamic.

-- name: GetBook :one
SELECT b.*,
       s.name AS series_name,
       rs.status AS reading_status, rs.progress, rs.rating, rs.started_at, rs.finished_at
FROM books b
LEFT JOIN series s ON s.id = b.series_id
LEFT JOIN reading_states rs ON rs.book_id = b.id
WHERE b.id = ?;

-- name: GetBookCoverInfo :one
SELECT uuid, cover_version FROM books WHERE id = ?;

-- name: AuthorsForBooks :many
SELECT ba.book_id, a.id, a.name
FROM book_authors ba JOIN authors a ON a.id = ba.author_id
WHERE ba.book_id IN (sqlc.slice('book_ids'))
ORDER BY ba.book_id, ba.position;

-- name: TagsForBook :many
SELECT t.name FROM book_tags bt JOIN tags t ON t.id = bt.tag_id
WHERE bt.book_id = ? ORDER BY t.name;

-- name: FilesForBook :many
SELECT id, format, size FROM book_files WHERE book_id = ? ORDER BY format;
