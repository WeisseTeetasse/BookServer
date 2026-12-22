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
	"regexp"
	"strings"
	"time"
	"unicode"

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

// Hardcover reads a review as Markdown and gives it back as plain text
// (review_raw, checked live 2026-12-19): "I *loved* it." comes back as
// "I loved it.".
var (
	mdLink  = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	mdRule  = regexp.MustCompile(`(?m)^[ \t]*([-*_])(?:[ \t]*[-*_]){2,}[ \t]*$`)
	mdLine  = regexp.MustCompile(`(?m)^[ \t]*(?:(?:#{1,6}|>|[-*+]|\d{1,9}[.)])[ \t]+|>)+`)
	mdMarks = strings.NewReplacer("*", "", "_", "", "~", "", "`", "", "\\", "")
	mdSpace = regexp.MustCompile(`\s+`)
)

// plainReview is a review without its Markdown marks and with its spaces
// and line breaks evened out: what is left of it in Hardcover's copy.
func plainReview(s string) string {
	s = mdLink.ReplaceAllString(s, "$1")
	s = mdRule.ReplaceAllString(s, "")
	s = mdLine.ReplaceAllString(s, "")
	s = mdMarks.Replace(s)
	return strings.TrimSpace(mdSpace.ReplaceAllString(s, " "))
}

// sameReview tells whether two texts are the same review, one of them
// perhaps as Hardcover gives it back. Only for recognising a review: whether
// one needs sending is decided on the exact text, so a change of formatting
// alone still goes out.
func sameReview(a, b string) bool {
	return plainReview(a) == plainReview(b)
}

// sameWords is looser: the same letters and digits in the same order.
// Hardcover's plain copy of some Markdown cannot be foreseen, but it keeps
// the words.
func sameWords(a, b string) bool {
	words := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return r
			}
			return -1
		}, plainReview(s))
	}
	return words(a) == words(b)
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
	// HardcoverSpoilers is that review's spoiler mark. nil: the one last seen.
	HardcoverSpoilers *bool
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
		seen = cleanReview(seen)
		seenSpoilers := cur.HardcoverSpoilers
		if in.HardcoverSpoilers != nil {
			seenSpoilers = *in.HardcoverSpoilers
		}
		// Nothing to send when Hardcover has exactly this (its formatting
		// would be lost for nothing).
		if text == cleanReview(cur.HardcoverText) && (text == "" || in.Spoilers == cur.HardcoverSpoilers) && seen == text {
			if _, err := tx.ExecContext(ctx, `DELETE FROM own_reviews WHERE book_id = ?`, bookID); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, `INSERT INTO own_reviews (book_id, body, spoilers, hc_text, hc_spoilers, state, written_at)
			VALUES (?, ?, ?, ?, ?, 'pending', ?)
			ON CONFLICT (book_id) DO UPDATE SET body = excluded.body, spoilers = excluded.spoilers,
				hc_text = excluded.hc_text, hc_spoilers = excluded.hc_spoilers, state = 'pending', written_at = excluded.written_at, sent_at = NULL`,
			bookID, text, in.Spoilers && text != "", seen, seenSpoilers && seen != "", t); err != nil {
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

// waitingReview is a review written here that Hardcover does not have yet.
type waitingReview struct {
	text, seen, title string // seen: Hardcover's review when ours was written
	spoilers          bool
	seenSpoilers      sql.NullBool // the mark of seen; not valid: not known
	written           time.Time
	hcBook            int64
	// The book's entry on the Hardcover shelves, as cached (ubID 0: none).
	ubID          int64
	there         string
	thereSpoilers bool
}

// reviewWaiting returns the book's review that the rules let go out (ok
// false: none). The sync and its preview both ask it.
func (s *Service) reviewWaiting(ctx context.Context, bookID int64, st SyncSettings) (w waitingReview, ok bool, err error) {
	if bookID <= 0 {
		return w, false, nil
	}
	ws, err := s.reviewsWaiting(ctx, bookID, st)
	w, ok = ws[bookID]
	return w, ok, err
}

// reviewsWaiting returns the reviews that the rules let go out, by book: one
// book's (bookID), or with bookID 0 every book's in one query (the preview).
func (s *Service) reviewsWaiting(ctx context.Context, bookID int64, st SyncSettings) (map[int64]waitingReview, error) {
	out := map[int64]waitingReview{}
	if d := st.direction("rating"); d != DirBoth && d != DirTo {
		return out, nil
	}
	where, args := "", []any{}
	if bookID != 0 {
		where, args = " AND o.book_id = ?", []any{bookID}
	}
	rows, err := s.Store.R.QueryContext(ctx, `SELECT o.book_id, o.body, o.hc_text, o.spoilers, o.hc_spoilers, o.written_at, b.title, b.hardcover_id,
			COALESCE(u.user_book_id, 0), COALESCE(u.review, ''), COALESCE(u.review_spoilers, 0)
		FROM own_reviews o JOIN books b ON b.id = o.book_id LEFT JOIN hc_user_books u ON u.hc_book_id = b.hardcover_id
		WHERE o.state = 'pending' AND b.hardcover_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM secondary_editions se WHERE se.book_id=b.id)`+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var w waitingReview
		if err := rows.Scan(&id, &w.text, &w.seen, &w.spoilers, &w.seenSpoilers, &w.written, &w.title, &w.hcBook, &w.ubID, &w.there, &w.thereSpoilers); err != nil {
			return nil, err
		}
		w.there = cleanReview(w.there)
		out[id] = w
	}
	return out, rows.Err()
}

// clashes tells whether Hardcover's review (there, with its spoiler mark) is
// one the owner did not see when writing ours. Ours may be there already, in
// Hardcover's plain copy (a retry after a lost or unconfirmed answer): that is
// no change made on Hardcover. A mark changed there counts too, unless ours
// says the same or there is no text left to mark.
func (w waitingReview) clashes(there string, spoilers bool) bool {
	if !sameReview(there, w.seen) && !sameWords(there, w.text) {
		return true
	}
	return w.seenSpoilers.Valid && there != "" && w.text != "" &&
		spoilers != w.seenSpoilers.Bool && spoilers != w.spoilers
}

// change is the review as one line of the preview or the history.
func (w waitingReview) change(bookID int64, there, outcome string) SyncChange {
	return SyncChange{BookID: bookID, HCBookID: w.hcBook, Title: w.title, Field: "review", Direction: DirTo,
		From: reviewSize(there), To: reviewSize(w.text), Outcome: outcome}
}

// pushReview sends the book's waiting review. It returns whether one is left
// waiting because pushes are not allowed now.
func (s *Service) pushReview(ctx context.Context, bookID int64, st SyncSettings, allowPush bool) (bool, error) {
	w, ok, err := s.reviewWaiting(ctx, bookID, st)
	// A book that is not on the Hardcover shelves keeps its review here; it
	// goes out once the book is back on them.
	if err != nil || !ok || w.ubID == 0 {
		return false, err
	}
	if !allowPush {
		return true, nil
	}
	text, spoilers, written, hcBook, ubID := w.text, w.spoilers, w.written, w.hcBook, w.ubID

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
	if w.clashes(there, ub.ReviewSpoiler) {
		return false, s.reviewConflict(ctx, bookID, hcBook, w.title, written, ub)
	}
	change := w.change(bookID, there, "done")
	if !same {
		// Only the review fields: the status and rating belong to the field
		// sync and its rules. A review alone leaves the status as it is
		// (checked live 2026-12-19), unlike a rating alone, and the cached
		// status may be older than Hardcover's (BS-21).
		obj := map[string]any{"review_has_spoilers": spoilers}
		if text == "" {
			obj["review_slate"] = emptySlate
		} else {
			obj["review_markdown"] = text
			obj["reviewed_at"] = written.Local().Format(time.DateOnly)
		}
		err := s.Client.UpdateUserBook(ctx, ubID, obj)
		if err == nil {
			ub, found, err = s.settledUserBook(ctx, ubID, func(ub UserBook) bool {
				return reviewAnswer(ub, there, text, spoilers) != answerOld
			})
			switch {
			case err != nil:
			case !found:
				err = errors.New("hardcover: the entry is gone; the review waits")
			case reviewAnswer(ub, there, text, spoilers) == answerOther:
				// Changed on Hardcover right as ours went out: ask, as
				// when it changed before.
				return false, s.reviewConflict(ctx, bookID, hcBook, w.title, written, ub)
			case reviewAnswer(ub, there, text, spoilers) == answerOld:
				// Hardcover may still be answering with the entry as it
				// was. Not sent until it shows ours: the review waits and
				// is checked again with the usual backoff.
				err = errors.New("hardcover: does not show the new review yet; it is checked again later")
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

// What an entry fetched after sending a review shows.
const (
	answerOld   = iota // the review as it was (maybe an old answer), or not yet our spoiler mark
	answerOurs         // ours, perhaps as Hardcover's plain copy, with our spoiler mark
	answerOther        // another review: changed on Hardcover meanwhile
)

// reviewAnswer sorts an entry fetched after sending text (with spoilers)
// over there, the review Hardcover had. Hardcover may answer with the entry
// as it was for a while (seen live 2026-12-19), so the old review never
// confirms a new one.
func reviewAnswer(ub UserBook, there, text string, spoilers bool) int {
	got := cleanReview(ub.Review)
	ours := got == text ||
		text != "" && got != "" && (sameReview(got, text) || !sameReview(got, there) && sameWords(got, text))
	switch {
	case ours && (text == "" || ub.ReviewSpoiler == spoilers):
		return answerOurs
	case ours, got == "", sameReview(got, there):
		return answerOld
	}
	return answerOther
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
