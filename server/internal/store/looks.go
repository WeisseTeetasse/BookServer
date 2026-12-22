package store

import (
	"context"
	"database/sql"
	"math"
	"time"
)

// Looks: time spent on a Kobo, or in the web reader, in a book that is not being
// read here (owner, 2026-12-22). Opening a book to check something, or to see whether it is any
// good, is not reading: it changes no status and counts in no figure. What the
// Kobo reports is held in kobo_looks. When the book becomes one that is being
// read, the looks since the day that reading began turn into reading done
// (reading_log); the others never count.

// Look is what one Kobo report brought for a book that is not being read.
type Look struct {
	BookID        int64
	At            time.Time
	Minutes       int64
	Was, Progress *float64 // 0..1; nil: not known
}

// LookDay is the looking done in a book on one local day.
type LookDay struct {
	Day     string // YYYY-MM-DD
	Minutes int64
	Start   time.Time // when it began: the first report, less the minutes it brought
	was     sql.NullFloat64
	end     sql.NullFloat64
	last    time.Time // the last report with a position
	looks   []Look
}

// LookDayOf is the day a look counts on: the local day of its report.
func LookDayOf(at time.Time) string { return at.In(time.Local).Format(time.DateOnly) }

// HoldLookTx keeps a look. The book's kobo_reading row must be there already.
func HoldLookTx(ctx context.Context, tx *sql.Tx, l Look) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO kobo_looks (book_id, at, minutes, progress_was, progress) VALUES (?, ?, ?, ?, ?)`,
		l.BookID, l.At.UTC(), l.Minutes, l.Was, l.Progress); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE kobo_reading SET look_minutes = look_minutes + ? WHERE book_id = ?", l.Minutes, l.BookID)
	return err
}

type rowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// LookDays are the looks held for a book, by day, oldest first.
func LookDays(ctx context.Context, q rowsQuerier, bookID int64) ([]LookDay, error) {
	rows, err := q.QueryContext(ctx, "SELECT at, minutes, progress_was, progress FROM kobo_looks WHERE book_id = ? ORDER BY at, id", bookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LookDay
	for rows.Next() {
		l := Look{BookID: bookID}
		var was, progress sql.NullFloat64
		if err := rows.Scan(&l.At, &l.Minutes, &was, &progress); err != nil {
			return nil, err
		}
		day := LookDayOf(l.At)
		if len(out) == 0 || out[len(out)-1].Day != day {
			at := l.At.In(time.Local)
			start := at.Add(-time.Duration(l.Minutes) * time.Minute)
			if midnight := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.Local); start.Before(midnight) {
				start = midnight
			}
			out = append(out, LookDay{Day: day, Start: start.UTC()})
		}
		d := &out[len(out)-1]
		d.Minutes += l.Minutes
		d.looks = append(d.looks, l)
		if progress.Valid {
			if !d.end.Valid {
				d.was = was
			}
			d.end, d.last = progress, l.At
		}
	}
	return out, rows.Err()
}

// DropLooksTx forgets the looks held for a book: they were only looks.
func DropLooksTx(ctx context.Context, tx *sql.Tx, bookID int64) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM kobo_looks WHERE book_id = ?", bookID)
	return err
}

// SettleLooksTx ends the looking in a book whose status changed. The looks
// from the local day of `from` on were reading and go to the reading history;
// earlier ones, or all of them when from is nil, are dropped.
func SettleLooksTx(ctx context.Context, tx *sql.Tx, bookID int64, from *time.Time) error {
	days, err := LookDays(ctx, tx, bookID)
	if err != nil || len(days) == 0 {
		return err
	}
	if from != nil {
		if err := countLooks(ctx, tx, bookID, days, LookDayOf(*from)); err != nil {
			return err
		}
	}
	return DropLooksTx(ctx, tx, bookID)
}

// BookPages is how many pages a book has; one that does not say counts as
// unknownPages.
func BookPages(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, bookID int64) (float64, error) {
	var pages float64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(b.page_count, 0),
			(SELECT NULLIF(hu.edition_pages, 0) FROM hc_user_books hu WHERE hu.hc_book_id = b.hardcover_id),
			(SELECT NULLIF(hb.pages, 0) FROM hc_books hb WHERE hb.id = b.hardcover_id), ?)
		FROM books b WHERE b.id = ?`, unknownPages, bookID).Scan(&pages)
	return pages, err
}

func countLooks(ctx context.Context, tx *sql.Tx, bookID int64, days []LookDay, from string) error {
	pages, err := BookPages(ctx, tx, bookID)
	if err != nil {
		return err
	}
	furthest := 0.0 // pages are read once
	for _, d := range days {
		if d.Day < from {
			continue
		}
		for _, l := range d.looks {
			if l.Minutes == 0 {
				continue
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO reading_log (source, at, book_id, minutes) VALUES ('library', ?, ?, ?)",
				l.At, bookID, l.Minutes); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "UPDATE kobo_reading SET look_minutes = MAX(look_minutes - ?, 0) WHERE book_id = ?", d.Minutes, bookID); err != nil {
			return err
		}
		if !d.end.Valid {
			continue
		}
		was, now, estimated := lookStep(d.was.Float64, d.end.Float64, d.Minutes, pages)
		if was = math.Max(was, furthest); now <= was {
			continue
		}
		furthest = now
		if _, err := tx.ExecContext(ctx, `INSERT INTO reading_log (source, at, book_id, progress_was, progress, estimated)
			VALUES ('library', ?, ?, ?, ?, ?)`, d.last, bookID, was, now, estimated); err != nil {
			return err
		}
	}
	return nil
}

const (
	// fastestPages is how many pages a minute can be read at most. A position
	// that moved further than that was moved by hand.
	fastestPages = 2.0
	// usualPages is what is taken to be read in a minute after such a jump
	// (home.DefaultMinutesPerPage, the other way round).
	usualPages = 1 / 1.2
	// unknownPages stands in for the length of a book without a page count.
	unknownPages = 300
)

// lookStep is the part of the book read on one day of looking, whose position
// went from was to end. People who look into a book leaf through it, so a
// distance nobody reads in that time does not count as read; what the minutes
// allow does. The estimate lies where the day began, not where it ended:
// jumping to the last chapter must not hide the pages read on the way there
// later (a step counts from the furthest one logged).
func lookStep(was, end float64, minutes int64, pages float64) (from, to float64, estimated bool) {
	was, end = math.Min(math.Max(was, 0), 1), math.Min(math.Max(end, 0), 1)
	if end < was {
		was = 0 // went back, most likely to begin at the beginning
	}
	if (end-was)*pages <= fastestPages*float64(minutes)+1e-6 { // rounding
		return was, end, false
	}
	return was, math.Min(was+usualPages*float64(minutes)/pages, end), true
}
