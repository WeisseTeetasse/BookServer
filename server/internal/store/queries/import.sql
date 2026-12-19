-- Queries for the import feature (internal/importer).

-- name: FindBookBySHA256 :one
SELECT b.id, b.uuid, b.title
FROM book_files f JOIN books b ON b.id = f.book_id
WHERE f.sha256 = ?
ORDER BY b.id LIMIT 1;

-- name: FindBookByISBN :one
SELECT id FROM books WHERE isbn = ? ORDER BY id LIMIT 1;

-- name: FindBookByTitleAuthor :one
SELECT b.id
FROM books b
JOIN book_authors ba ON ba.book_id = b.id
JOIN authors a ON a.id = ba.author_id
WHERE b.title = sqlc.arg(title) COLLATE NOCASE AND a.name = sqlc.arg(author) COLLATE NOCASE
ORDER BY b.id LIMIT 1;

-- name: InsertBook :one
INSERT INTO books (uuid, title, sort_title, subtitle, description, language, publisher,
                   published_date, isbn, series_id, series_index, cover_version, cover_color,
                   added_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpsertAuthor :one
INSERT INTO authors (name, sort_name) VALUES (?, ?)
ON CONFLICT (name) DO UPDATE SET name = authors.name
RETURNING id;

-- name: UpsertSeries :one
INSERT INTO series (name, sort_name) VALUES (?, ?)
ON CONFLICT (name) DO UPDATE SET name = series.name
RETURNING id;

-- name: UpsertTag :one
INSERT INTO tags (name) VALUES (?)
ON CONFLICT (name) DO UPDATE SET name = tags.name
RETURNING id;

-- name: AddBookAuthor :exec
INSERT OR IGNORE INTO book_authors (book_id, author_id, position) VALUES (?, ?, ?);

-- name: AddBookTag :exec
INSERT OR IGNORE INTO book_tags (book_id, tag_id) VALUES (?, ?);

-- name: InsertBookFile :exec
INSERT INTO book_files (book_id, format, path, size, sha256, created_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: ListBooksWithCover :many
SELECT id, uuid FROM books WHERE cover_version > 0 ORDER BY id;

-- name: CoverRebuilt :exec
-- A new thumbnail: bump cover_version so cached images are refetched.
UPDATE books SET cover_color = ?, cover_version = MAX(cover_version, cover_serial) + 1, cover_serial = MAX(cover_version, cover_serial) + 1
WHERE id = ? AND cover_version > 0;

-- name: ImportJobParams :many
-- Params of import jobs that will still run (to keep their staged files).
SELECT params FROM jobs WHERE kind = 'import' AND status IN ('queued', 'running');

-- Removing books (duplicate review).

-- name: BookFilePaths :many
SELECT format, path FROM book_files WHERE book_id = ? ORDER BY format;

-- name: DeleteBookRow :one
DELETE FROM books WHERE id = ? RETURNING uuid;

-- name: PruneAuthors :exec
DELETE FROM authors WHERE NOT EXISTS (SELECT 1 FROM book_authors ba WHERE ba.author_id = authors.id);

-- name: PruneSeries :exec
DELETE FROM series WHERE NOT EXISTS (SELECT 1 FROM books b WHERE b.series_id = series.id);

-- name: PruneTags :exec
DELETE FROM tags WHERE NOT EXISTS (SELECT 1 FROM book_tags bt WHERE bt.tag_id = tags.id);

-- name: ReplaceEpubFile :execrows
UPDATE book_files SET path = ?, size = ?, sha256 = ?, created_at = ?
WHERE book_id = ? AND format = 'epub';

-- name: DeleteKepubFile :many
DELETE FROM book_files WHERE book_id = ? AND format = 'kepub' RETURNING path;

-- name: TouchBook :exec
UPDATE books SET updated_at = ? WHERE id = ?;

-- name: EpubFileOf :one
SELECT path, size, sha256 FROM book_files WHERE book_id = ? AND format = 'epub';
