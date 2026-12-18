-- name: CreateJob :one
INSERT INTO jobs (kind, title, params, created_at)
VALUES (?, ?, ?, ?)
RETURNING *;

-- name: GetJob :one
SELECT * FROM jobs WHERE id = ?;

-- name: ListJobs :many
SELECT * FROM jobs ORDER BY id DESC LIMIT ?;

-- name: ListJobsByStatus :many
SELECT * FROM jobs WHERE status IN (sqlc.slice('statuses')) ORDER BY id DESC LIMIT ?;

-- name: ClaimNextJob :one
UPDATE jobs SET status = 'running', started_at = ?
WHERE id = (SELECT id FROM jobs WHERE status = 'queued' ORDER BY id LIMIT 1)
RETURNING *;

-- name: UpdateJobProgress :exec
UPDATE jobs SET progress = ?, message = ? WHERE id = ? AND status = 'running';

-- name: FinishJob :one
UPDATE jobs SET status = ?, result = ?, error = ?, progress = ?, message = ?, finished_at = ?
WHERE id = ?
RETURNING *;

-- name: CancelQueuedJob :one
UPDATE jobs SET status = 'canceled', finished_at = ?
WHERE id = ? AND status = 'queued'
RETURNING *;

-- name: RequeueRunningJobs :execrows
UPDATE jobs SET status = 'queued', started_at = NULL WHERE status = 'running';

-- name: PruneFinishedJobs :execrows
DELETE FROM jobs
WHERE status IN ('done', 'failed', 'canceled') AND finished_at < ?;

-- name: ListJobOutlines :many
-- Every kept job, newest first, without its progress, result or error
-- (GET /jobs/tasks groups them by task).
SELECT id, kind, params, status, finished_at FROM jobs ORDER BY id DESC;

-- name: ClaimNextJobExcept :one
-- The oldest queued job whose kind is not blocked (its lane is busy).
UPDATE jobs SET status = 'running', started_at = ?
WHERE id = (SELECT q.id FROM jobs q WHERE q.status = 'queued' AND q.kind NOT IN (sqlc.slice('blocked')) ORDER BY q.id LIMIT 1)
RETURNING *;
