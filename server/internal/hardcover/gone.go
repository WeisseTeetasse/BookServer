package hardcover

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"bookserver/internal/review"
	"bookserver/internal/store/dbq"
)

// Books whose Hardcover record is gone (owner, 2026-12-22). Hardcover merges
// duplicates: the old record stays, without editions and shelf entries, and
// names the one that replaced it (canonical_id). A deleted record is only
// missing from the answers. The library book keeps everything it shows, is
// not synced any more, and waits in the review queue: link it to another
// Hardcover book (the replacement is suggested) or keep it as it is.
const (
	GoneKind = "hardcover.gone"

	ReasonMerged  = "merged"
	ReasonDeleted = "deleted"

	ActionKeep = "keep" // stay linked to the old record, and do not ask again
)

// missingFor is how long a record must be missing, in every answer, before
// it counts as deleted: one bad answer proves nothing.
const missingFor = time.Hour

// goneRecord is the SQL condition for a merged or deleted hc_books row h.
const goneRecord = `(h.canonical_id IS NOT NULL OR h.gone = 1)`

// GoneQueueKind is what to register with the review queue.
func (s *Service) GoneQueueKind() review.Kind {
	return review.Kind{
		Actions: []string{ActionLink, ActionKeep},
		Resolve: func(ctx context.Context, item dbq.ReviewItem, d review.Decision) (int64, error) {
			b, err := s.Store.RQ.BookForMatching(ctx, item.BookID)
			if err != nil || !b.HardcoverID.Valid {
				return 0, err
			}
			old := b.HardcoverID.Int64
			// Other editions linked to the same record go along.
			books, err := s.Store.RQ.LibraryBooksForHCIDs(ctx, []sql.NullInt64{b.HardcoverID})
			if err != nil {
				return 0, err
			}
			switch d.Action {
			case ActionLink:
				if d.Choice == nil || *d.Choice <= 0 || *d.Choice == old {
					return 0, fmt.Errorf("%w: link needs another Hardcover book as choice", review.ErrBadAction)
				}
				for _, o := range books {
					if _, err := s.SetMatch(ctx, o.ID, *d.Choice); err != nil {
						return 0, err
					}
				}
				return 0, nil
			case ActionKeep:
				return 0, s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
					for _, o := range books {
						if _, err := tx.ExecContext(ctx, `INSERT INTO hc_matches (book_id, state, hc_book_id, kept_hc_id, updated_at)
							VALUES (?1, 'auto', ?2, ?2, ?3) ON CONFLICT (book_id) DO UPDATE SET kept_hc_id = excluded.kept_hc_id`, o.ID, old, now()); err != nil {
							return err
						}
					}
					return nil
				})
			}
			return 0, errors.New("unknown action")
		},
	}
}

// removeQuestions drops what the review queue asks about a book's link.
func removeQuestions(ctx context.Context, q *dbq.Queries, bookID int64) ([]int64, error) {
	ids, err := review.RemoveTx(ctx, q, ReviewKind, bookID)
	if err != nil {
		return nil, err
	}
	gone, err := review.RemoveTx(ctx, q, GoneKind, bookID)
	return append(ids, gone...), err
}

// checkLinks asks Hardcover whether the records of all linked books are
// still there, and puts books whose record is gone into the review queue.
func (s *Service) checkLinks(ctx context.Context) error {
	ids, err := s.queryIDs(ctx, `SELECT DISTINCT hardcover_id FROM books WHERE hardcover_id IS NOT NULL ORDER BY 1`)
	if err != nil {
		return err
	}
	var back []int64
	for part := range slices.Chunk(ids, 100) {
		links, err := s.Client.Links(ctx, part)
		if err != nil {
			return err
		}
		if len(links) == 0 && len(part) > 1 {
			// All of them at once: something is wrong with the answer.
			slog.WarnContext(ctx, "Hardcover's answer had none of the linked books in it; nothing was changed", "code", "HC-281", "books", len(part))
			continue
		}
		b, err := s.recordLinks(ctx, part, links)
		if err != nil {
			return err
		}
		back = append(back, b...)
	}
	// Changes made here meanwhile were not sent.
	if err := s.queueBooks(ctx, back); err != nil {
		return err
	}
	return s.askGone(ctx)
}

// recordLinks notes which records are merged or missing. It returns the
// library books whose record is there again.
func (s *Service) recordLinks(ctx context.Context, ids []int64, links map[int64]int64) (back []int64, err error) {
	err = s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		back = nil
		for _, id := range ids {
			row, err := q.GetHCBook(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				continue // not fetched yet
			}
			if err != nil {
				return err
			}
			was := row
			canonical, there := links[id]
			switch {
			case there:
				row.MissingSince, row.Gone = sql.NullTime{}, 0
				row.CanonicalID = sql.NullInt64{Int64: canonical, Valid: canonical != 0 && canonical != id}
			case !row.MissingSince.Valid:
				row.MissingSince = sql.NullTime{Time: now(), Valid: true}
			case now().Sub(row.MissingSince.Time) >= missingFor:
				row.Gone = 1
			}
			if row.MissingSince == was.MissingSince && row.Gone == was.Gone && row.CanonicalID == was.CanonicalID {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE hc_books SET canonical_id = ?, missing_since = ?, gone = ? WHERE id = ?`,
				row.CanonicalID, row.MissingSince, row.Gone, id); err != nil {
				return err
			}
			if there && !row.CanonicalID.Valid { // was missing or merged
				books, err := q.LibraryBooksForHCIDs(ctx, []sql.NullInt64{{Int64: id, Valid: true}})
				if err != nil {
					return err
				}
				for _, b := range books {
					back = append(back, b.ID)
				}
			}
		}
		return nil
	})
	return back, err
}

// askGone brings the review queue in line with the records: a question for
// each book whose record is gone, unless the owner keeps it, and none for
// books linked elsewhere since or whose record is back. Of several editions
// linked to one record only the first is asked about.
func (s *Service) askGone(ctx context.Context) error {
	const waits = `FROM books b JOIN hc_books h ON h.id = b.hardcover_id LEFT JOIN hc_matches m ON m.book_id = b.id
		WHERE ` + goneRecord + ` AND m.kept_hc_id IS NOT b.hardcover_id
		AND NOT EXISTS (SELECT 1 FROM secondary_editions se WHERE se.book_id = b.id)`
	settled, err := s.queryIDs(ctx, `SELECT id FROM review_items WHERE kind = ? AND book_id NOT IN (SELECT b.id `+waits+`)`, GoneKind)
	if err != nil {
		return err
	}
	for _, id := range settled {
		if err := s.Store.WQ.DeleteReviewItem(ctx, id); err != nil {
			return err
		}
	}
	if s.Review != nil {
		s.Review.Resolved(settled...)
	}
	ask, err := s.queryIDs(ctx, `SELECT b.id `+waits+` AND NOT EXISTS (SELECT 1 FROM review_items r WHERE r.kind = ? AND r.book_id = b.id) ORDER BY b.id`, GoneKind)
	if err != nil {
		return err
	}
	for _, id := range ask {
		if err := s.askGoneBook(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) askGoneBook(ctx context.Context, id int64) error {
	lb, b, err := s.localBook(ctx, id)
	if err != nil {
		return err
	}
	rec, err := s.Store.RQ.GetHCBook(ctx, b.HardcoverID.Int64)
	if err != nil {
		return err
	}
	reason := ReasonDeleted
	var cands []Candidate
	if rec.CanonicalID.Valid {
		reason = ReasonMerged
		books, err := s.Client.Books(ctx, Background, []int64{rec.CanonicalID.Int64})
		if err != nil {
			return err
		}
		for _, r := range books {
			cands = append(cands, Candidate{Book: r, BookID: r.ID, Score: 1, Reasons: []string{"merged"}})
		}
	}
	if len(cands) == 0 {
		if cands, _, err = s.findCandidates(ctx, lb); err != nil {
			return err
		}
		cands = slices.DeleteFunc(cands, func(c Candidate) bool { return c.BookID == rec.ID || c.Book.CanonicalID != 0 })
		cands = cands[:min(len(cands), 5)]
	}
	books := make([]Book, len(cands))
	for i, c := range cands {
		books[i] = c.Book
	}
	if err := s.saveBooks(ctx, books); err != nil {
		return err
	}
	js, _ := json.Marshal(nonNil(cands))
	var added []int64
	err = s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		cur, err := q.BookForMatching(ctx, id)
		if err != nil || cur.HardcoverID != b.HardcoverID {
			return err // linked elsewhere while Hardcover was asked
		}
		// Only the candidates: the book stays matched as it was.
		if _, err := tx.ExecContext(ctx, `INSERT INTO hc_matches (book_id, state, hc_book_id, candidates, updated_at)
			VALUES (?, 'auto', ?, ?, ?) ON CONFLICT (book_id) DO UPDATE SET candidates = excluded.candidates`, id, b.HardcoverID, string(js), now()); err != nil {
			return err
		}
		item, err := review.AddTx(ctx, q, review.Item{Kind: GoneKind, BookID: id, Reason: reason})
		added = []int64{item.ID}
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil // deleted meanwhile
	}
	if err == nil && len(added) > 0 {
		if s.Review != nil {
			s.Review.Added(added...)
		}
		s.publish(Event{What: "matches", BookIDs: []int64{id}})
	}
	return err
}

func (s *Service) queryIDs(ctx context.Context, q string, args ...any) ([]int64, error) {
	rows, err := s.Store.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
