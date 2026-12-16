package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// LogQuery filters the server log (GET /api/logs). Zero values mean "any".
type LogQuery struct {
	MinLevel int      // slog level
	Areas    []string // empty = all
	Text     string   // in message or code
	BookID   int64
	JobID    int64
	Before   int64 // id, for paging
	Limit    int
}

// LogRow is one stored log entry.
type LogRow struct {
	ID      int64
	At      time.Time
	Level   int
	Area    string
	Code    string
	Message string
	BookID  sql.NullInt64
	JobID   sql.NullInt64
	Details string // JSON
}

// ListLogs returns matching entries, newest first.
func (s *Store) ListLogs(ctx context.Context, q LogQuery) ([]LogRow, error) {
	var where []string
	var args []any
	where = append(where, "level >= ?")
	args = append(args, q.MinLevel)
	if len(q.Areas) > 0 {
		where = append(where, "area IN ("+strings.TrimSuffix(strings.Repeat("?,", len(q.Areas)), ",")+")")
		for _, a := range q.Areas {
			args = append(args, a)
		}
	}
	if t := strings.TrimSpace(q.Text); t != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(t) + "%"
		where = append(where, `(message LIKE ? ESCAPE '\' OR code LIKE ? ESCAPE '\' OR details LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like)
	}
	if q.BookID > 0 {
		where = append(where, "book_id = ?")
		args = append(args, q.BookID)
	}
	if q.JobID > 0 {
		where = append(where, "job_id = ?")
		args = append(args, q.JobID)
	}
	if q.Before > 0 {
		where = append(where, "id < ?")
		args = append(args, q.Before)
	}
	limit := q.Limit
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	args = append(args, limit)
	rows, err := s.R.QueryContext(ctx,
		"SELECT id, at, level, area, code, message, book_id, job_id, details FROM log_entries WHERE "+
			strings.Join(where, " AND ")+" ORDER BY id DESC LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LogRow{}
	for rows.Next() {
		var r LogRow
		if err := rows.Scan(&r.ID, &r.At, &r.Level, &r.Area, &r.Code, &r.Message, &r.BookID, &r.JobID, &r.Details); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
