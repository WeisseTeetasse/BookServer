-- Hardcover cache (see migrations/*_hardcover.sql).

-- name: UpsertHCBook :exec
INSERT INTO hc_books (id, title, subtitle, slug, authors, series_name, series_position,
                      release_year, pages, image_url, description, rating, users_count, isbns, fetched_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
  title = excluded.title,
  subtitle = COALESCE(excluded.subtitle, hc_books.subtitle),
  slug = COALESCE(excluded.slug, hc_books.slug),
  authors = CASE WHEN excluded.authors = '[]' THEN hc_books.authors ELSE excluded.authors END,
  series_name = COALESCE(excluded.series_name, hc_books.series_name),
  -- The number belongs to the series named with it: never kept across names.
  series_position = CASE
    WHEN excluded.series_name IS NULL OR excluded.series_name = hc_books.series_name
    THEN COALESCE(excluded.series_position, hc_books.series_position)
    ELSE excluded.series_position END,
  release_year = COALESCE(excluded.release_year, hc_books.release_year),
  pages = COALESCE(excluded.pages, hc_books.pages),
  image_url = COALESCE(excluded.image_url, hc_books.image_url),
  description = COALESCE(excluded.description, hc_books.description),
  rating = COALESCE(excluded.rating, hc_books.rating),
  users_count = COALESCE(excluded.users_count, hc_books.users_count),
  isbns = CASE WHEN excluded.isbns = '[]' THEN hc_books.isbns ELSE excluded.isbns END,
  fetched_at = excluded.fetched_at;

-- name: AddHCPlaceholder :exec
-- A book Hardcover's answer left out, so it is not asked for again at once.
-- What is known about it stays.
INSERT INTO hc_books (id, title, fetched_at, genres) VALUES (?, ?, ?, '[]')
ON CONFLICT (id) DO UPDATE SET fetched_at = excluded.fetched_at, genres = COALESCE(hc_books.genres, '[]');

-- name: SetHCBookRemovable :exec
-- The details that can be removed on Hardcover as a full answer has them,
-- none included (UpsertHCBook keeps what is there when it gets none: search
-- results leave details out).
UPDATE hc_books SET subtitle = ?, description = ?, pages = ?, series_name = ?, series_position = ?,
  genres = ?, moods = ? WHERE id = ?;

-- name: GetHCBook :one
SELECT * FROM hc_books WHERE id = ?;

-- name: HCBooksByIDs :many
SELECT * FROM hc_books WHERE id IN (sqlc.slice('ids'));

-- name: HCBookIDsMissingDetails :many
-- Books on lists or shelves, or linked to a library book, that we know only
-- by id, whose details are old, or whose genres were never asked for. Those of a merged or deleted one stay as
-- they are (gone.go).
SELECT DISTINCT x.id FROM (
  SELECT hc_book_id AS id FROM hc_list_books
  UNION SELECT hc_book_id AS id FROM hc_user_books
  UNION SELECT hardcover_id AS id FROM books WHERE hardcover_id IS NOT NULL
) x LEFT JOIN hc_books b ON b.id = x.id
WHERE b.id IS NULL OR (b.fetched_at < sqlc.arg('stale_before') OR b.genres IS NULL) AND b.canonical_id IS NULL AND b.gone = 0
LIMIT sqlc.arg('lim');

-- name: UpsertHCList :exec
INSERT INTO hc_lists (id, name, slug, description, books_count, ranked, own, position, remote_updated_at, fetched_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
  name = excluded.name, slug = excluded.slug, description = excluded.description,
  books_count = excluded.books_count, ranked = excluded.ranked, own = excluded.own,
  position = excluded.position, remote_updated_at = excluded.remote_updated_at,
  fetched_at = excluded.fetched_at;

-- name: DeleteHCListsNotIn :exec
DELETE FROM hc_lists WHERE id NOT IN (sqlc.slice('keep'));

-- name: DeleteAllHCLists :exec
DELETE FROM hc_lists;

-- name: ListHCLists :many
SELECT * FROM hc_lists ORDER BY own DESC, position, name;

-- name: GetHCList :one
SELECT * FROM hc_lists WHERE id = ?;

-- name: DeleteHCListBooks :exec
DELETE FROM hc_list_books WHERE list_id = ?;

-- name: InsertHCListBook :exec
INSERT OR REPLACE INTO hc_list_books (list_id, hc_book_id, position) VALUES (?, ?, ?);

-- name: HCListBooks :many
SELECT lb.position, b.*
FROM hc_list_books lb JOIN hc_books b ON b.id = lb.hc_book_id
WHERE lb.list_id = ?
ORDER BY lb.position, b.title;

-- name: HCListTotals :one
-- How many books a list has, and how many of them are in the library.
SELECT COUNT(*) AS total,
       CAST(COALESCE(SUM(EXISTS (SELECT 1 FROM books l WHERE l.hardcover_id = lb.hc_book_id)), 0) AS INTEGER) AS owned
FROM hc_list_books lb JOIN hc_books b ON b.id = lb.hc_book_id
WHERE lb.list_id = ?;

-- name: HCListBookIDs :many
-- The first books of a list, in the order of HCListBooks (lim -1: all).
SELECT lb.hc_book_id
FROM hc_list_books lb JOIN hc_books b ON b.id = lb.hc_book_id
WHERE lb.list_id = ?
ORDER BY lb.position, b.title, lb.rowid
LIMIT sqlc.arg('lim');

-- name: HCStatusTotals :one
-- How many books have a status, and how many of them are in the library.
SELECT COUNT(*) AS total,
       CAST(COALESCE(SUM(EXISTS (SELECT 1 FROM books l WHERE l.hardcover_id = ub.hc_book_id)), 0) AS INTEGER) AS owned
FROM hc_user_books ub WHERE ub.status = ?;

-- name: HCStatusBookIDs :many
-- The first books of a status, most recently added first (without that date:
-- last changed), books without any date last (lim -1: all). The dates are
-- stored in UTC, so their text sorts by time.
SELECT hc_book_id FROM hc_user_books WHERE status = ?
ORDER BY COALESCE(date_added, remote_updated_at) DESC, remote_updated_at DESC, hc_book_id
LIMIT sqlc.arg('lim');

-- name: UpsertHCUserBook :exec
INSERT INTO hc_user_books (hc_book_id, user_book_id, status, rating, progress, progress_pages,
                           started_at, finished_at, date_added, remote_updated_at, fetched_at,
                           read_id, edition_pages, review, reviewed_at, review_spoilers, audio)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (hc_book_id) DO UPDATE SET
  user_book_id = excluded.user_book_id, status = excluded.status, rating = excluded.rating,
  progress = excluded.progress, progress_pages = excluded.progress_pages,
  started_at = excluded.started_at, finished_at = excluded.finished_at,
  date_added = excluded.date_added, remote_updated_at = excluded.remote_updated_at,
  fetched_at = excluded.fetched_at, read_id = excluded.read_id, edition_pages = excluded.edition_pages,
  review = excluded.review, reviewed_at = excluded.reviewed_at, review_spoilers = excluded.review_spoilers,
  audio = excluded.audio;

-- name: DeleteHCUserBooksFetchedBefore :exec
-- After a full refresh, rows not seen again were removed on Hardcover.
DELETE FROM hc_user_books WHERE fetched_at < ?;

-- name: ListHCUserBooks :many
SELECT ub.*, b.title, b.authors, b.image_url, b.slug
FROM hc_user_books ub LEFT JOIN hc_books b ON b.id = ub.hc_book_id
ORDER BY ub.remote_updated_at DESC, ub.hc_book_id;

-- name: LibraryBooksForHCIDs :many
SELECT id, hardcover_id FROM books WHERE hardcover_id IN (sqlc.slice('ids'));

-- name: GetHCMatch :one
SELECT * FROM hc_matches WHERE book_id = ?;

-- name: UpsertHCMatch :exec
INSERT INTO hc_matches (book_id, state, hc_book_id, score, method, candidates, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (book_id) DO UPDATE SET
  state = excluded.state, hc_book_id = excluded.hc_book_id, score = excluded.score,
  method = excluded.method, candidates = excluded.candidates, updated_at = excluded.updated_at;

-- name: ListHCMatchesByState :many
SELECT * FROM hc_matches WHERE state IN (sqlc.slice('states'))
ORDER BY updated_at, book_id LIMIT ? OFFSET ?;

-- name: CountHCMatchesByState :many
SELECT state, COUNT(*) AS n FROM hc_matches GROUP BY state;

-- name: SetBookHardcoverID :exec
UPDATE books SET hardcover_id = ?, updated_at = ? WHERE id = ?;

-- name: BookForMatching :one
SELECT id, title, subtitle, isbn, published_date, hardcover_id FROM books WHERE id = ?;

-- name: BookIDsWithoutMatch :many
-- Library books never matched (no hc_matches row and no hardcover_id).
SELECT b.id FROM books b LEFT JOIN hc_matches m ON m.book_id = b.id
WHERE m.book_id IS NULL AND b.hardcover_id IS NULL
ORDER BY b.id;

-- name: SetBookISBNIfEmpty :exec
UPDATE books SET isbn = ?, updated_at = ? WHERE id = ? AND (isbn IS NULL OR isbn = '');

-- name: AllBookIDs :many
SELECT id FROM books ORDER BY id;

-- name: GetHCSearch :one
SELECT * FROM hc_search_cache WHERE key = ?;

-- name: PutHCSearch :exec
INSERT OR REPLACE INTO hc_search_cache (key, hc_book_ids, fetched_at) VALUES (?, ?, ?);

-- name: PruneHCSearch :exec
DELETE FROM hc_search_cache WHERE fetched_at < ?;

-- name: DeleteSetting :exec
DELETE FROM settings WHERE key = ?;
