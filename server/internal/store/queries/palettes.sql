-- name: PalettesForBooks :many
-- Only palettes of the current cover.
SELECT p.book_id, p.colors
FROM cover_palettes p JOIN books b ON b.id = p.book_id AND b.cover_version = p.cover_version
WHERE p.book_id IN (sqlc.slice('book_ids'));

-- name: BooksMissingPalette :many
SELECT b.id, b.uuid, b.cover_version
FROM books b LEFT JOIN cover_palettes p ON p.book_id = b.id
WHERE b.cover_version > 0 AND (p.book_id IS NULL OR p.cover_version != b.cover_version OR p.accent IS NULL)
ORDER BY b.id
LIMIT ?;

-- name: UpsertPalette :exec
-- No accent: the cover could not be read. Colours it gave before stay.
INSERT INTO cover_palettes (book_id, cover_version, colors, accent) VALUES (?, ?, ?, ?)
ON CONFLICT (book_id) DO UPDATE SET cover_version = excluded.cover_version,
  colors = CASE WHEN excluded.accent = '' AND cover_version = excluded.cover_version THEN colors ELSE excluded.colors END, accent = excluded.accent;
