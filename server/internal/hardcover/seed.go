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
// lower Kobo reports until one passes it (or the status changes).
const qSeedProgress = `
UPDATE reading_states AS rs SET
  progress = ub.progress, progress_seed = ub.progress, progress_seeded_at = ?1, updated_at = ?1
FROM books b JOIN hc_user_books ub ON ub.hc_book_id = b.hardcover_id
WHERE b.id = rs.book_id
  AND (?2 = 0 OR rs.book_id = ?2)
  AND rs.status = 'reading'
  AND COALESCE(rs.progress, 0) = 0
  AND rs.progress_seeded_at IS NULL
  AND ub.status IN ('reading', 'paused')
  AND ub.progress > 0 AND ub.progress < 1
  AND NOT EXISTS (SELECT 1 FROM kobo_reading kr WHERE kr.book_id = rs.book_id AND kr.progress_percent > 0)
RETURNING book_id, progress`

// SeedProgress takes Hardcover's progress over for one book (bookID 0: every
// book) where the rule above allows it. It uses the cached Hardcover shelf,
// so it costs no Hardcover requests. It returns the books it changed.
func (s *Service) SeedProgress(ctx context.Context, bookID int64) ([]int64, error) {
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
