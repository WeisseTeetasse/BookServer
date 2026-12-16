-- name: InsertLogEntry :one
INSERT INTO log_entries (at, level, area, code, message, book_id, job_id, details)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: PruneLogEntries :execrows
DELETE FROM log_entries WHERE at < ?;
