package review

import (
	"context"
	"log/slog"

	"bookserver/internal/store/dbq"
)

// KindRate asks for stars and a review of a book finished on a Kobo (owner,
// 2026-12-19). It is answered with PUT /books/{id}/review, which removes it;
// its only action here is to skip it.
const KindRate = "reading.rate"

// ReasonHardcoverChanged marks a rating prompt that is back because the
// review changed on Hardcover while ours was waiting to be sent.
const ReasonHardcoverChanged = "hardcoverChanged"

// RateKind is the rating prompt. Skipping leaves the book read and unrated;
// after a change on Hardcover it keeps Hardcover's review.
func (q *Queue) RateKind() Kind {
	return Kind{
		Actions: []string{"skip"},
		Resolve: func(ctx context.Context, item dbq.ReviewItem, _ string, _ *int64) (int64, error) {
			_, err := q.Store.W.ExecContext(ctx, `DELETE FROM own_reviews WHERE book_id = ? AND state = 'conflict'`, item.BookID)
			return 0, err
		},
	}
}

// CloseRated drops a book's rating prompt when it no longer applies: the
// book was rated somewhere else since (book page, Hardcover), or is not read
// any more. Whoever changes a reading state calls it afterwards. A prompt
// that holds a review Hardcover disagrees with stays: its text is not sent.
func (q *Queue) CloseRated(ctx context.Context, bookID int64) {
	if q == nil {
		return
	}
	rows, err := q.Store.W.QueryContext(ctx, `DELETE FROM review_items
		WHERE kind = ? AND book_id = ? AND reason != ? AND (
			NOT EXISTS (SELECT 1 FROM reading_states rs WHERE rs.book_id = review_items.book_id AND rs.status = 'read')
			OR EXISTS (SELECT 1 FROM reading_states rs JOIN reading_changes rc ON rc.book_id = rs.book_id AND rc.field = 'rating'
				WHERE rs.book_id = review_items.book_id AND rs.rating IS NOT NULL AND rc.changed_at > review_items.created_at))
		RETURNING id`, KindRate, bookID, ReasonHardcoverChanged)
	var ids []int64
	if err == nil {
		for rows.Next() {
			var id int64
			if err = rows.Scan(&id); err != nil {
				break
			}
			ids = append(ids, id)
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
	}
	if err != nil {
		slog.WarnContext(ctx, "Could not check whether a rating prompt still applies", "code", "REV-210", "book", bookID, "err", err)
		return
	}
	q.Resolved(ids...)
}
