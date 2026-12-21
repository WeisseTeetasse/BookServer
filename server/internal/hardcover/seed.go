package hardcover

import (
	"context"
	"fmt"
	"log/slog"
)

// Progress taken over from Hardcover once (owner, 2026-12-18).
//
// Progress normally comes only from a Kobo (sync rules: progress goes
// library -> Hardcover). One exception: a book being read, with no progress
// here, that no Kobo has reported progress for, takes Hardcover's progress
// once, so a Kobo's first sync of the book opens it near that spot. The
// value is kept as reading_states.progress_seed; the Kobo package ignores
// lower Kobo reports until one passes it (or the status changes). With the
// progress rule set to off nothing is taken over (owner, 2026-12-19).
var qSeedProgress = `
UPDATE reading_states AS rs SET
  progress = ub.progress, progress_seed = ub.progress, progress_seeded_at = ?1, updated_at = ?1
FROM books b JOIN hc_user_books ub ON ub.hc_book_id = b.hardcover_id
WHERE b.id = rs.book_id
  AND (?2 = 0 OR rs.book_id = ?2)
  AND ` + seedRule("rs.status", "rs.progress") + `
RETURNING book_id, progress`

// seedAllowed reports whether the sync rules allow the seed, for the sync and
// its preview alike.
func seedAllowed(st SyncSettings) bool { return st.Progress != DirOff }

// seedRule is the rule above as SQL, for the sync and its preview alike.
// status and progress are the library's values (SQL expressions); b, rs and
// ub are the book, its reading state and its Hardcover shelf entry.
func seedRule(status, progress string) string {
	return status + ` = 'reading'
  AND COALESCE(` + progress + `, 0) = 0
  AND rs.progress_seeded_at IS NULL AND NOT EXISTS (SELECT 1 FROM secondary_editions se WHERE se.book_id=b.id)
  AND ub.status IN ('reading', 'paused')
  AND ub.progress > 0 AND ub.progress < 1
  AND NOT EXISTS (SELECT 1 FROM kobo_reading kr WHERE kr.book_id = b.id AND kr.progress_percent > 0)`
}

const qSeedDue = `
SELECT b.id, ub.progress FROM books b
JOIN hc_user_books ub ON ub.hc_book_id = b.hardcover_id
LEFT JOIN reading_states rs ON rs.book_id = b.id
WHERE %s AND `

var (
	qSeedDueNow = qSeedDue + seedRule("rs.status", "rs.progress")
	// Once "reading" is taken over from Hardcover: that clears the progress
	// of a book that was read (applyPulls).
	qSeedDueAfterPull = qSeedDue + seedRule("'reading'", "CASE WHEN rs.status = 'read' THEN NULL ELSE rs.progress END")
)

// seedsDue returns the progress SeedProgress would take over under the given
// rules, by book: for one book (bookID), or with bookID 0 for every book in
// one query (the preview). Books without one are left out. It changes
// nothing. afterPull: once the book's status has been taken over from
// Hardcover as "reading".
func (s *Service) seedsDue(ctx context.Context, bookID int64, st SyncSettings, afterPull bool) (map[int64]float64, error) {
	out := map[int64]float64{}
	if !seedAllowed(st) {
		return out, nil
	}
	q := qSeedDueNow
	if afterPull {
		q = qSeedDueAfterPull
	}
	where, args := "b.hardcover_id IS NOT NULL", []any{}
	if bookID != 0 {
		where, args = "b.id = ?", []any{bookID}
	}
	rows, err := s.Store.R.QueryContext(ctx, fmt.Sprintf(q, where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var p float64
		if err := rows.Scan(&id, &p); err != nil {
			return nil, err
		}
		out[id] = p
	}
	return out, rows.Err()
}

// SeedProgress takes Hardcover's progress over for one book (bookID 0: every
// book) where the rule above and the sync rules allow it. It uses the cached Hardcover shelf,
// so it costs no Hardcover requests. It returns the books it changed.
func (s *Service) SeedProgress(ctx context.Context, bookID int64, st SyncSettings) ([]int64, error) {
	if !seedAllowed(st) {
		return nil, nil
	}
	rows, err := s.Store.W.QueryContext(ctx, qSeedProgress, now(), bookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	var pct []float64
	for rows.Next() {
		var id int64
		var p float64
		if err := rows.Scan(&id, &p); err != nil {
			return ids, err
		}
		ids = append(ids, id)
		pct = append(pct, p)
	}
	if err := rows.Err(); err != nil {
		return ids, err
	}
	rows.Close()
	for i, id := range ids {
		var title string
		_ = s.Store.R.QueryRowContext(ctx, "SELECT title FROM books WHERE id = ?", id).Scan(&title)
		slog.Info(fmt.Sprintf("Took over Hardcover's progress for %q once: %.0f%%. A Kobo opens it there on its first sync.", title, pct[i]*100),
			"code", "HCS-160", "book", id)
	}
	if len(ids) > 0 {
		s.publishLibrary(ids)
	}
	return ids, nil
}
