package hardcover

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"bookserver/internal/review"
	"bookserver/internal/store/dbq"
)

// Changing the match of a book that is linked already, by hand from its
// book page (owner, 2026-12-26: a book linked to the wrong Hardcover book).
//
// What belonged to the wrong book must not stick to this one, and what is
// the library's own goes on to the right one:
//   - Reading values the sync took over from the wrong book (status,
//     rating, dates, progress), and not changed here since, go back to what
//     they were before; the sync history says which. The first comparison
//     with the new book then runs as for a newly linked book (the agreement
//     with the old one does not count for the new one: loadRows).
//   - Open conflicts with the wrong book go.
//   - A book on Up next stays on Up next: the new book goes on the list.
//   - On request, the wrong book is taken off the Hardcover shelves (and
//     its Up next list), through the same queue as a deleted book's entry,
//     unless another library book is linked to it.
//   - Details and covers edited by hand stay (apply.go keeps own edits);
//     Hardcover's details of the new book replace the old one's.
//   - Quotes sent to the wrong book stay there.

// ChangeMatchResult is the match after a change, and what was done.
type ChangeMatchResult struct {
	Match    MatchView
	Restored []string // reading fields that went back to their value from before the wrong book
	Removing bool     // the old book is being taken off the Hardcover shelves
}

// ChangeMatch links the book to another Hardcover book (hcBookID > 0) and
// cleans up after the old link; removeOld also takes the old book off the
// Hardcover shelves. For a book not linked yet it is SetMatch.
func (s *Service) ChangeMatch(ctx context.Context, bookID, hcBookID int64, removeOld bool) (ChangeMatchResult, error) {
	b, err := s.Store.RQ.BookForMatching(ctx, bookID)
	if err != nil {
		return ChangeMatchResult{}, err
	}
	old := b.HardcoverID.Int64
	if !b.HardcoverID.Valid || hcBookID <= 0 || old == hcBookID {
		m, err := s.SetMatch(ctx, bookID, hcBookID)
		return ChangeMatchResult{Match: m}, err
	}
	var res ChangeMatchResult
	if res.Restored, err = s.restorePulled(ctx, bookID, old); err != nil {
		return res, err
	}
	var resolved []int64
	res.Match, err = s.setMatch(ctx, bookID, hcBookID, func(q *dbq.Queries, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM hc_sync_conflicts WHERE book_id = ?`, bookID); err != nil {
			return err
		}
		if resolved, err = review.RemoveTx(ctx, q, KindConflict, bookID); err != nil {
			return err
		}
		var shared bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM books WHERE hardcover_id = ?)`, old).Scan(&shared); err != nil || shared {
			return err // another library book still has the old book: its shelf entry and list place are that book's
		}
		if err := s.carryUpNext(ctx, tx, bookID, old); err != nil {
			return err
		}
		if !removeOld {
			return nil
		}
		r, err := tx.ExecContext(ctx, `INSERT INTO hc_removals (hc_book_id, user_book_id, title, queued_at, next_at)
			SELECT ?1, u.user_book_id, coalesce(h.title, ?2), ?3, ?3
			FROM (SELECT 1) LEFT JOIN hc_user_books u ON u.hc_book_id = ?1 LEFT JOIN hc_books h ON h.id = ?1
			WHERE true ON CONFLICT (hc_book_id) DO NOTHING`, old, b.Title, now())
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		res.Removing = n > 0
		return err
	})
	if err != nil {
		return res, err
	}
	if s.Review != nil {
		s.Review.Resolved(resolved...)
	}
	if res.Removing {
		s.RemovalQueued()
	}
	slog.InfoContext(ctx, fmt.Sprintf("%q is now matched to another Hardcover book.", b.Title), "code", "HC-160",
		"book", bookID, "from", old, "to", hcBookID, "restored", res.Restored, "removeOld", res.Removing)
	return res, nil
}

// carryUpNext puts the book on Up next again, as the new Hardcover book,
// when the old one was on an Up next list and the book is not being read.
func (s *Service) carryUpNext(ctx context.Context, tx *sql.Tx, bookID, old int64) error {
	lists, err := s.upNextLists(ctx)
	if err != nil || len(lists) == 0 {
		return err
	}
	var listed bool
	for _, l := range lists {
		if listed {
			break
		}
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM hc_list_books WHERE list_id = ? AND hc_book_id = ?)`, l, old).Scan(&listed); err != nil {
			return err
		}
	}
	if !listed {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO hc_up_next_queue (book_id, wanted, next_at)
		SELECT ?1, 1, ?2 WHERE coalesce((SELECT status FROM reading_states WHERE book_id = ?1), 'want') <> 'reading'
		ON CONFLICT (book_id) DO NOTHING`, bookID, now())
	if err == nil {
		s.wake()
	}
	return err
}

// pulledEntry is one line of the sync history.
type pulledEntry struct {
	field, direction, from, to string
	hcBookID                   int64
}

// restorePulled puts back the reading values that the sync took over from
// the Hardcover book old and that were not changed here since: per field,
// the newest finished changes in the history, as long as they are pulls
// from old, lead back to the value from before them. The history keeps the
// last syncLogKeep lines; a value whose pull is no longer there stays.
func (s *Service) restorePulled(ctx context.Context, bookID, old int64) ([]string, error) {
	r, ok, err := s.loadRow(ctx, bookID)
	if err != nil || !ok || r.HCBookID != old {
		return nil, err // not compared with old (another edition is, or its record is gone): nothing was taken over
	}
	rows, err := s.Store.R.QueryContext(ctx, `SELECT field, direction, hc_book_id, coalesce(old_value, ''), coalesce(new_value, '')
		FROM hc_sync_log WHERE book_id = ? AND outcome = 'done' ORDER BY id DESC`, bookID)
	if err != nil {
		return nil, err
	}
	byField := map[string][]pulledEntry{}
	for rows.Next() {
		var e pulledEntry
		var hc sql.NullInt64
		if err := rows.Scan(&e.field, &e.direction, &hc, &e.from, &e.to); err != nil {
			rows.Close()
			return nil, err
		}
		e.hcBookID = hc.Int64
		byField[e.field] = append(byField[e.field], e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var back []SyncChange
	for _, f := range syncFields {
		es := byField[f]
		n := 0
		for n < len(es) && es[n].direction == DirFrom && es[n].hcBookID == old {
			n++
		}
		if n == 0 || !same(f, r.Local[f], es[0].to) {
			continue // the newest change is the library's, or changed since
		}
		was := es[n-1].from
		if same(f, r.Local[f], was) {
			continue
		}
		back = append(back, SyncChange{BookID: bookID, HCBookID: old, Title: r.Title, Field: f,
			Direction: "none", From: r.Local[f], To: was, Outcome: "done",
			Message: "taken back: it came from the Hardcover book matched before"})
	}
	if len(back) == 0 {
		return nil, nil
	}
	// applyPulls keeps the library's rules for a status; the dates it takes
	// for one are the values the book goes back to.
	target := map[string]string{}
	for f, v := range r.Local {
		target[f] = v
	}
	for _, c := range back {
		target[c.Field] = c.To
	}
	if target["status"] == "" {
		target["status"] = "want"
	}
	r.Remote = target
	if err := s.applyPulls(ctx, r, back); err != nil {
		return nil, err
	}
	s.writeLog(ctx, back)
	s.publishLibrary([]int64{bookID})
	fields := make([]string, len(back))
	for i, c := range back {
		fields[i] = c.Field
	}
	return fields, nil
}

// errNotLinked: there is no current link to describe.
var errNotLinked = errors.New("not linked")

// LinkedShelf is how the Hardcover book a library book is linked to stands
// on the user's Hardcover account: its shelf status ("" not on the shelves)
// and whether it is on an Up next list.
type LinkedShelf struct {
	Book   BookView
	Status string
	UpNext bool
}

// linkedShelf describes the current link of a book (errNotLinked: none).
func (s *Service) linkedShelf(ctx context.Context, hcBookID int64) (LinkedShelf, error) {
	books, err := s.cachedBooks(ctx, []int64{hcBookID})
	if err != nil {
		return LinkedShelf{}, err
	}
	if len(books) == 0 {
		return LinkedShelf{}, errNotLinked
	}
	views, err := s.views(ctx, books)
	if err != nil || len(views) == 0 {
		return LinkedShelf{}, err
	}
	out := LinkedShelf{Book: views[0]}
	var st sql.NullString
	err = s.Store.R.QueryRowContext(ctx, `SELECT status FROM hc_user_books WHERE hc_book_id = ?
		AND NOT EXISTS (SELECT 1 FROM hc_removals d WHERE d.hc_book_id = ?1)`, hcBookID).Scan(&st)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if st.String != "ignored" {
		out.Status = st.String
	}
	lists, err := s.upNextLists(ctx)
	if err != nil {
		return out, err
	}
	for _, l := range lists {
		if out.UpNext {
			break
		}
		if err := s.Store.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM hc_list_books WHERE list_id = ? AND hc_book_id = ?)`,
			l, hcBookID).Scan(&out.UpNext); err != nil {
			return out, err
		}
	}
	return out, nil
}
