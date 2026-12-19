package hardcover

// The owner's own reviews, written here (own_reviews) and sent to Hardcover.
// They travel with the book's sync: same queue, same retries, after the
// status and rating have gone out. They follow the rating's direction rule.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"bookserver/internal/review"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// Review states beside the ones stored in own_reviews.
const (
	ReviewNone     = "none"
	ReviewPending  = "pending"
	ReviewSent     = "sent"
	ReviewConflict = "conflict"
)

var (
	ErrNotRead   = errors.New("only a book that is Read can be rated and reviewed")
	ErrBadRating = errors.New("the rating must be between 0.5 and 5 stars, in half steps")
	ErrTooLong   = fmt.Errorf("the review is longer than %d characters", maxReview)
)

const maxReview = 50000

// OwnReview is what the rating form starts from.
type OwnReview struct {
	Status   string
	Rating   *float64
	Text     string
	Spoilers bool
	State    string // none | pending | sent | conflict
	// Linked: the book has a Hardcover record the review can go to.
	Linked bool
	// What Hardcover has, as last seen.
	HardcoverText     string
	HardcoverSpoilers bool
	Slug              string
}

// cleanReview makes texts comparable: Hardcover trims and may change line ends.
func cleanReview(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

// OwnReview returns the owner's rating and review of a book: the one waiting
// here, else the one Hardcover has. sql.ErrNoRows if there is no such book.
func (s *Service) OwnReview(ctx context.Context, bookID int64) (OwnReview, error) {
	return ownReview(ctx, s.Store.R, bookID)
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func ownReview(ctx context.Context, db queryRower, bookID int64) (OwnReview, error) {
	var (
		o                      OwnReview
		rating                 sql.NullFloat64
		body, state, hc, slug  sql.NullString
		spoil, hcSpoil, hcBook sql.NullInt64
		shelved                bool
	)
	err := db.QueryRowContext(ctx, `SELECT COALESCE(rs.status, 'want'), rs.rating, b.hardcover_id, hb.slug,
			ow.body, ow.spoilers, ow.state, hu.hc_book_id IS NOT NULL, hu.review, hu.review_spoilers
		FROM books b
		LEFT JOIN reading_states rs ON rs.book_id = b.id
		LEFT JOIN own_reviews ow ON ow.book_id = b.id
		LEFT JOIN hc_user_books hu ON hu.hc_book_id = b.hardcover_id
		LEFT JOIN hc_books hb ON hb.id = b.hardcover_id
		WHERE b.id = ?`, bookID).Scan(&o.Status, &rating, &hcBook, &slug, &body, &spoil, &state, &shelved, &hc, &hcSpoil)
	if err != nil {
		return o, err
	}
	if rating.Valid {
		o.Rating = &rating.Float64
	}
	o.Linked, o.Slug = hcBook.Valid, slug.String
	o.HardcoverText, o.HardcoverSpoilers = hc.String, hcSpoil.Int64 != 0
	switch {
	case body.Valid && (state.String != ReviewSent || !shelved):
		o.Text, o.Spoilers, o.State = body.String, spoil.Int64 != 0, state.String
	case hc.String != "":
		o.Text, o.Spoilers, o.State = hc.String, hcSpoil.Int64 != 0, ReviewSent
	default:
		o.State = ReviewNone
	}
	return o, nil
}

// ReviewInput is the answered rating form.
type ReviewInput struct {
	Rating   float64
	Text     string
	Spoilers bool
	// HardcoverText is the Hardcover review the form showed; sending replaces
	// only that one. nil: the one last seen.
	HardcoverText *string
}

// SaveOwnReview stores stars and review together, settles the rating prompt
// and sends both to Hardcover (later, if it cannot be reached now).
func (s *Service) SaveOwnReview(ctx context.Context, bookID int64, in ReviewInput) error {
	if in.Rating < 0.5 || in.Rating > 5 || in.Rating*2 != float64(int(in.Rating*2)) {
		return ErrBadRating
	}
	text := cleanReview(in.Text)
	if len([]rune(text)) > maxReview {
		return ErrTooLong
	}
	var resolved []int64
	t := now()
	err := s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		cur, err := ownReview(ctx, tx, bookID)
		if err != nil {
			return err
		}
		if cur.Status != "read" {
			return ErrNotRead
		}
		if err := store.UpdateReadingStateTx(ctx, tx, bookID, store.ReadingUpdate{Rating: &in.Rating}, t); err != nil {
			return err
		}
		seen := cur.HardcoverText
		if in.HardcoverText != nil {
			seen = *in.HardcoverText
		}
		// Nothing to send when Hardcover has exactly this (its formatting
		// would be lost for nothing).
		if text == cleanReview(cur.HardcoverText) && (text == "" || in.Spoilers == cur.HardcoverSpoilers) && cleanReview(seen) == text {
			if _, err := tx.ExecContext(ctx, `DELETE FROM own_reviews WHERE book_id = ?`, bookID); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, `INSERT INTO own_reviews (book_id, body, spoilers, hc_text, state, written_at)
			VALUES (?, ?, ?, ?, 'pending', ?)
			ON CONFLICT (book_id) DO UPDATE SET body = excluded.body, spoilers = excluded.spoilers,
				hc_text = excluded.hc_text, state = 'pending', written_at = excluded.written_at, sent_at = NULL`,
			bookID, text, in.Spoilers && text != "", cleanReview(seen), t); err != nil {
			return err
		}
		resolved, err = review.RemoveTx(ctx, q, review.KindRate, bookID)
		return err
	})
	if err != nil {
		return err
	}
	if s.Review != nil {
		s.Review.Resolved(resolved...)
	}
	s.publishLibrary([]int64{bookID})
	s.PushReading(ctx, []int64{bookID})
	return nil
}

func (s *Service) closeRated(ctx context.Context, bookID int64) {
	if s.Review != nil {
		s.Review.CloseRated(ctx, bookID)
	}
}

// emptySlate is the one value that clears a review on Hardcover.
var emptySlate = map[string]any{"document": map[string]any{"object": "document", "children": []any{
	map[string]any{"object": "block", "type": "paragraph", "data": map[string]any{}, "children": []any{
		map[string]any{"object": "text", "text": ""}}}}}}

// pushReview sends the book's waiting review. It returns whether one is left
// waiting because pushes are not allowed now.
func (s *Service) pushReview(ctx context.Context, bookID int64, st SyncSettings, allowPush bool) (bool, error) {
	var (
		text, seen, title string
		status            string
		spoilers          bool
		written           time.Time
		hcBook, ubID      int64
	)
	// A book that is not on the Hardcover shelves keeps its review here; it
	// goes out once the book is back on them.
	err := s.Store.R.QueryRowContext(ctx, `SELECT o.body, o.hc_text, o.spoilers, o.written_at, b.title, b.hardcover_id, u.user_book_id, u.status
		FROM own_reviews o JOIN books b ON b.id = o.book_id JOIN hc_user_books u ON u.hc_book_id = b.hardcover_id
		WHERE o.book_id = ? AND o.state = 'pending'`, bookID).Scan(&text, &seen, &spoilers, &written, &title, &hcBook, &ubID, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if d := st.direction("rating"); d != DirBoth && d != DirTo {
		return false, nil
	}
	if !allowPush {
		return true, nil
	}

	// The cache can be half an hour old: look at what is there now, so a
	// review changed on Hardcover is never overwritten unseen.
	ub, found, err := s.Client.UserBook(ctx, ubID)
	if err != nil {
		return false, err
	}
	if !found {
		return false, errors.New("hardcover: the entry is gone; the review waits")
	}
	there := cleanReview(ub.Review)
	same := there == text && (text == "" || ub.ReviewSpoiler == spoilers)
	if there != seen && there != text {
		return false, s.reviewConflict(ctx, bookID, hcBook, title, written, ub)
	}
	change := SyncChange{BookID: bookID, HCBookID: hcBook, Title: title, Field: "review", Direction: DirTo,
		From: reviewSize(there), To: reviewSize(text), Outcome: "done"}
	if !same {
		// The status goes along, as with a rating: the one both agreed on,
		// since the entry just fetched may still show an older one.
		obj := map[string]any{"status_id": StatusID(status), "review_has_spoilers": spoilers}
		if text == "" {
			obj["review_slate"] = emptySlate
		} else {
			obj["review_markdown"] = text
			obj["reviewed_at"] = written.Local().Format(time.DateOnly)
		}
		err := s.Client.UpdateUserBook(ctx, ubID, obj)
		if err == nil {
			ub, found, err = s.settledUserBook(ctx, ubID, func(ub UserBook) bool {
				got := cleanReview(ub.Review)
				return got == text || got != there && (got == "") == (text == "")
			})
			if err == nil && (!found || (ub.Review == "") != (text == "")) {
				err = errors.New("hardcover: did not take the review")
			}
		}
		if err != nil {
			change.Outcome, change.Message = "failed", err.Error()
			s.writeLog(ctx, []SyncChange{change})
			return false, err
		}
	}
	if err := s.saveRemoteReview(ctx, hcBook, ub); err != nil {
		return false, err
	}
	// Unless it was written again meanwhile.
	if _, err := s.Store.W.ExecContext(ctx, `UPDATE own_reviews SET state = 'sent', sent_at = ? WHERE book_id = ? AND written_at = ?`,
		now(), bookID, written); err != nil {
		return false, err
	}
	s.writeLog(ctx, []SyncChange{change})
	s.publish(Event{What: "sync", BookIDs: []int64{bookID}})
	s.publishLibrary([]int64{bookID})
	return false, nil
}

// saveRemoteReview caches only the review of an entry; its other fields
// belong to the field sync and may be an old answer here.
func (s *Service) saveRemoteReview(ctx context.Context, hcBook int64, ub UserBook) error {
	var at any
	if ub.ReviewedAt != nil {
		at = ub.ReviewedAt.UTC()
	}
	_, err := s.Store.W.ExecContext(ctx, `UPDATE hc_user_books SET review = ?, reviewed_at = ?, review_spoilers = ? WHERE hc_book_id = ?`,
		sql.NullString{String: ub.Review, Valid: ub.Review != ""}, at, ub.ReviewSpoiler, hcBook)
	return err
}

// reviewConflict keeps our text and asks again: Hardcover has a review the
// form did not show.
func (s *Service) reviewConflict(ctx context.Context, bookID, hcBook int64, title string, written time.Time, ub UserBook) error {
	if err := s.saveRemoteReview(ctx, hcBook, ub); err != nil {
		return err
	}
	var added int64
	err := s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE own_reviews SET state = 'conflict' WHERE book_id = ? AND written_at = ?`, bookID, written)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil // written again meanwhile; that one is queued
		}
		it, err := review.AddTx(ctx, q, review.Item{Kind: review.KindRate, BookID: bookID, Reason: review.ReasonHardcoverChanged})
		added = it.ID
		return err
	})
	if err != nil || added == 0 {
		return err
	}
	slog.InfoContext(ctx, fmt.Sprintf("The review of %q changed on Hardcover; yours was not sent and waits on the review page.", title),
		"code", "HCS-141", "book", bookID, "hcBook", hcBook)
	if s.Review != nil {
		s.Review.Added(added)
	}
	s.publishLibrary([]int64{bookID})
	return nil
}

// reviewSize stands for a review in the sync history; its text stays out.
func reviewSize(t string) string {
	if t == "" {
		return ""
	}
	return fmt.Sprintf("%d characters", len([]rune(t)))
}
