package store

import (
	"context"
	"database/sql"
	"math"
	"time"

	"bookserver/internal/store/dbq"
)

// ReadingUpdate changes a book's reading state; nil fields stay as they are.
type ReadingUpdate struct {
	Status   *string  // want | reading | read | dnf
	Progress *float64 // 0..1
	Rating   *float64 // 0..5 in half steps; 0 clears it

	// StartedAt is when reading began, for Status "reading" on a book that has
	// no start date or is read again (nil: now). Times in the future are not believed.
	StartedAt *time.Time

	// FinishedAt is when the book was finished, for Status "read" (nil: now).
	// Times in the future, or before the book was started, are not believed.
	FinishedAt *time.Time

	// Again: Status "reading" is a new reading also of a book that was given
	// up (dnf): its start and progress go, as those of a read book do.
	Again bool

	// LooksFrom is for Status "read" of a book finished on a Kobo: what was
	// held as looks since that day was reading (looks.go). For "reading" that
	// day is the start; any other change of status drops the looks.
	LooksFrom *time.Time
}

// UpdateReadingState applies u to the book's reading state and the rules
// that keep it consistent. Returns sql.ErrNoRows if the book does not exist.
func (s *Store) UpdateReadingState(ctx context.Context, bookID int64, u ReadingUpdate, now time.Time) error {
	return s.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error { return UpdateReadingStateTx(ctx, tx, bookID, u, now) })
}

// UpdateReadingStateTx is UpdateReadingState inside the caller's transaction.
func UpdateReadingStateTx(ctx context.Context, tx *sql.Tx, bookID int64, u ReadingUpdate, now time.Time) error {
	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM books WHERE id = ?", bookID).Scan(&exists); err != nil {
		return err
	}

	status := "want"
	var progress, rating sql.NullFloat64
	var started, finished sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT status, progress, rating, started_at, finished_at
		FROM reading_states WHERE book_id = ?`, bookID).Scan(&status, &progress, &rating, &started, &finished)
	if err != nil && err != sql.ErrNoRows {
		return err
	}

	before := status

	setNow := func(t *sql.NullTime) {
		if !t.Valid {
			*t = sql.NullTime{Time: now, Valid: true}
		}
	}

	if u.Status != nil && *u.Status != status {
		prev := status
		status = *u.Status
		switch status {
		case "want":
			progress, started, finished = sql.NullFloat64{}, sql.NullTime{}, sql.NullTime{}
		case "reading":
			if prev == "read" || u.Again { // reading again
				progress, started = sql.NullFloat64{}, sql.NullTime{}
			}
			if !started.Valid && u.StartedAt != nil && u.StartedAt.Before(now) {
				started = sql.NullTime{Time: *u.StartedAt, Valid: true}
			}
			setNow(&started)
			finished = sql.NullTime{}
		case "read":
			progress = sql.NullFloat64{Float64: 1, Valid: true}
			at := now
			if u.FinishedAt != nil && u.FinishedAt.Before(now) {
				at = *u.FinishedAt
			}
			if !started.Valid {
				started = sql.NullTime{Time: at, Valid: true}
			} else if at.Before(started.Time) {
				at = started.Time
			}
			finished = sql.NullTime{Time: at, Valid: true}
		case "dnf":
			// The start stays as it is: giving up on a book says nothing
			// about when it was started, and a made-up date would also go
			// to Hardcover (owner, 2026-12-19).
			finished = sql.NullTime{}
		}
	}

	if u.Progress != nil {
		p := math.Min(math.Max(*u.Progress, 0), 1)
		progress = sql.NullFloat64{Float64: p, Valid: true}
		if p > 0 && status == "want" {
			status = "reading"
			setNow(&started)
		}
	}
	if status == "read" { // a read book is at 100 %, whatever progress came with it (owner, 2026-12-17)
		progress = sql.NullFloat64{Float64: 1, Valid: true}
	}

	if u.Rating != nil {
		r := math.Round(math.Min(math.Max(*u.Rating, 0), 5)*2) / 2
		rating = sql.NullFloat64{Float64: r, Valid: r > 0}
	}

	_, err = tx.ExecContext(ctx, `INSERT INTO reading_states
			(book_id, status, progress, rating, started_at, finished_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (book_id) DO UPDATE SET status = excluded.status, progress = excluded.progress,
			rating = excluded.rating, started_at = excluded.started_at,
			finished_at = excluded.finished_at, updated_at = excluded.updated_at`,
		bookID, status, progress, rating, started, finished, now)
	if err != nil || status == before {
		return err
	}
	from := u.LooksFrom
	switch {
	case status == "reading" && u.StartedAt != nil && u.StartedAt.Before(now):
		from = u.StartedAt
	case status == "reading":
		from = &now
	case status != "read":
		from = nil
	}
	return SettleLooksTx(ctx, tx, bookID, from)
}
