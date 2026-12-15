-- The review queue (internal/review).

-- name: AddReviewItem :one
INSERT INTO review_items (kind, book_id, other_book_id, reason, created_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (kind, book_id) DO UPDATE SET other_book_id = excluded.other_book_id, reason = excluded.reason
RETURNING *;

-- name: GetReviewItem :one
SELECT * FROM review_items WHERE id = ?;

-- name: ListReviewItems :many
SELECT * FROM review_items ORDER BY created_at, id LIMIT ?;

-- name: ListReviewItemsByKind :many
SELECT * FROM review_items WHERE kind IN (sqlc.slice('kinds')) ORDER BY created_at, id LIMIT ?;

-- name: CountReviewItems :many
SELECT kind, COUNT(*) AS n FROM review_items GROUP BY kind ORDER BY kind;

-- name: DeleteReviewItem :exec
DELETE FROM review_items WHERE id = ?;

-- name: DeleteReviewItemFor :many
DELETE FROM review_items WHERE kind = ? AND book_id = ? RETURNING id;
