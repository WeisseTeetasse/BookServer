package kobo

// Looks into books that are not being read (owner, 2026-12-22). A Kobo calls a
// book "Reading" as soon as it is opened, and so does the web reader. Here it takes more: a book to read
// is being read from the first day with Settings.ReadingMinutes in it, and a
// read or given-up book only when the person says so. reading.go holds the
// looks and asks, store/looks.go turns them into reading.

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"bookserver/internal/review"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// Actions of the question whether a book is being read again.
const (
	ActionReread   = "reread"
	ActionJustLook = "justLooking"
)

// RereadKind is the question asked after a longer look into a read or given-up
// book. Yes starts a new reading on the day of that look; no forgets the looks.
func (s *Service) RereadKind() review.Kind {
	return review.Kind{
		Actions: []string{ActionReread, ActionJustLook},
		Resolve: func(ctx context.Context, item dbq.ReviewItem, d review.Decision) (int64, error) {
			if d.Action == ActionJustLook {
				return 0, s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error { return store.DropLooksTx(ctx, tx, item.BookID) })
			}
			return 0, s.startReread(ctx, item.BookID)
		},
	}
}

// waiting reports whether the book has a review item of this kind.
func waiting(ctx context.Context, q rowQuerier, kind string, bookID int64) (bool, error) {
	var is bool
	err := q.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM review_items WHERE kind = ? AND book_id = ?)", kind, bookID).Scan(&is)
	return is, err
}

// rereadFrom is the first day with enough looking in it to ask. If the mark
// was raised since, it is the day with the most.
func rereadFrom(days []store.LookDay, mark int64) (from int) {
	for i, d := range days {
		if d.Minutes >= mark {
			return i
		}
		if d.Minutes > days[from].Minutes {
			from = i
		}
	}
	return from
}

// RereadLook is what the question is about: the day the book was opened for
// longer, and the minutes in it from that day on.
type RereadLook struct {
	Day     string // YYYY-MM-DD
	Minutes int64
}

// RereadLook returns it for a book; nil when nothing is held for it.
func (s *Service) RereadLook(ctx context.Context, bookID int64) (*RereadLook, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	days, err := store.LookDays(ctx, s.Store.R, bookID)
	if err != nil || len(days) == 0 {
		return nil, err
	}
	days = days[rereadFrom(days, st.RereadMinutes):]
	l := &RereadLook{Day: days[0].Day}
	for _, d := range days {
		l.Minutes += d.Minutes
	}
	return l, nil
}

// startReread makes a read or given-up book one that is being read, since the
// day the looks were long enough to ask. If the Kobo finished it meanwhile, it
// is read again right away, and the rating prompt follows.
func (s *Service) startReread(ctx context.Context, bookID int64) error {
	st, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	var asks int64
	var day string
	err = s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		lib, err := libraryReading(ctx, tx, bookID)
		if err != nil {
			return err
		}
		days, err := store.LookDays(ctx, tx, bookID)
		if err != nil {
			return err
		}
		if lib.Status != "read" && lib.Status != "dnf" || len(days) == 0 {
			return review.ErrStale
		}
		from := days[rereadFrom(days, st.RereadMinutes)]
		day = from.Day
		kr, err := koboReadingOf(ctx, tx, bookID)
		if err != nil {
			return err
		}
		// The look may have been in the web reader, which leaves kobo_reading as
		// it was: with a Finished of the reading before.
		ps, err := placesOf(ctx, tx, bookID)
		if err != nil {
			return err
		}
		web := ps[webKey]
		if web != nil && !web.At.Before(from.Start) && (kr == nil || kr.Status != "Reading" && ps.at(kr).Before(web.At) || web.At.After(ps.at(kr))) {
			kr = web.take(kr)
			if web.finished() {
				kr.Status, kr.LastModified = "Finished", web.At
			}
			if err := adopt(ctx, tx, bookID, kr); err != nil {
				return err
			}
		}
		u := store.ReadingUpdate{Status: ptr("reading"), Again: true, StartedAt: &from.Start}
		if kr != nil {
			u.Progress = share(kr.ProgressPercent)
		}
		if err := store.UpdateReadingStateTx(ctx, tx, bookID, u, now); err != nil {
			return err
		}
		if kr == nil || kr.Status != "Finished" {
			return nil
		}
		if err := store.UpdateReadingStateTx(ctx, tx, bookID, store.ReadingUpdate{Status: ptr("read"), FinishedAt: &kr.LastModified}, now); err != nil {
			return err
		}
		it, err := review.AddTx(ctx, q, review.Item{Kind: review.KindRate, BookID: bookID})
		asks = it.ID
		return err
	})
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, fmt.Sprintf("You are reading book %d again, since %s.", bookID, day), "code", "KOB-153", "book", bookID)
	if s.Review != nil {
		if asks != 0 {
			s.Review.Added(asks)
		}
		s.Review.CloseRated(ctx, bookID)
	}
	if s.Library != nil {
		s.Library("reading", []int64{bookID})
	}
	if s.ReadingChanged != nil {
		s.ReadingChanged(context.WithoutCancel(ctx), []int64{bookID})
	}
	return nil
}
