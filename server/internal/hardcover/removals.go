package hardcover

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"bookserver/internal/store/dbq"
)

func (s *Service) RemovalQueued() {
	s.publish(Event{What: "sync"})
	s.wake()
}

type removal struct {
	id, book, entry int64
	title           string
	attempts        int
}

// Called under syncMu with the same pinned account as the normal drain.
// Never hold a SQLite writer across network I/O.
func (s *Service) drainRemovals(ctx context.Context) bool {
	for i := 0; i < 50; i++ {
		var r removal
		err := s.Store.R.QueryRowContext(ctx, `SELECT id,hc_book_id,coalesce(user_book_id,0),title,attempts
 FROM hc_removals WHERE next_at<=? ORDER BY next_at,id LIMIT 1`, now()).Scan(&r.id, &r.book, &r.entry, &r.title, &r.attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return true
		}
		if err != nil {
			slog.Warn("Cannot read pending removals", "code", "HCS-241", "err", err)
			return false
		}
		if err = s.removeEntry(ctx, r); err != nil {
			if errors.Is(err, ErrAccountChanged) || ctx.Err() != nil {
				return false
			}
			_, saveErr := s.Store.W.ExecContext(ctx, `UPDATE hc_removals SET attempts=attempts+1,next_at=?,last_error=? WHERE id=?`, now().Add(backoff(r.attempts+1)), "Shelf removal: "+err.Error(), r.id)
			if saveErr != nil {
				slog.Warn("Cannot schedule removal retry", "code", "HCS-242", "err", saveErr)
				return false
			}
			if isAccountError(err) {
				s.failState(ctx, err)
				return false
			}
		}
		s.publish(Event{What: "sync"})
	}
	return true
}

func (s *Service) removeEntry(ctx context.Context, r removal) error {
	me, err := s.account(ctx)
	if err != nil {
		return err
	}
	ub, found, err := s.Client.UserBookForBook(ctx, me.ID, r.book)
	if err != nil {
		return err
	}
	// A re-created remote entry has a different identity. Never delete it on retry.
	replaced := found && r.entry != 0 && r.entry != ub.ID
	if found && !replaced {
		if ub.ID <= 0 || ub.BookID != r.book {
			return errors.New("unexpected Hardcover shelf identity")
		}
		// A new local link cancels the intent via trigger. Check again after lookup
		// and remember the resolved identity even if the mutation response is lost.
		res, err := s.Store.W.ExecContext(ctx, `UPDATE hc_removals SET user_book_id=? WHERE id=? AND NOT EXISTS
 (SELECT 1 FROM books WHERE hardcover_id=?)`, ub.ID, r.id, r.book)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		if err = s.leaveUpNextFor(ctx, r); err != nil {
			return err
		}
		if err = s.Client.DeleteUserBook(ctx, ub.ID); err != nil {
			return err
		}
	} else if !found {
		// Off the shelves already; a place on Up next may be left.
		var linked bool
		if err := s.Store.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM books WHERE hardcover_id = ?)`, r.book).Scan(&linked); err != nil {
			return err
		}
		if !linked {
			if err := s.leaveUpNextFor(ctx, r); err != nil {
				return err
			}
		}
	}
	return s.commitFor(ctx, func() error {
		return s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, "DELETE FROM hc_removals WHERE id=?", r.id)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n == 0 {
				return err
			}
			outcome, message := "done", "removed from shelves"
			if replaced {
				outcome, message = "skipped", "shelf entry changed"
			} else {
				if _, err = tx.ExecContext(ctx, "DELETE FROM hc_user_books WHERE hc_book_id=?", r.book); err != nil {
					return err
				}
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO hc_sync_log(at,book_id,hc_book_id,title,field,direction,old_value,new_value,outcome,message)
 VALUES(?,0,?,?,'book','toHardcover','','',?,?)`, now(), r.book, r.title, outcome, message)
			if err == nil {
				if outcome == "done" {
					slog.Info(fmt.Sprintf("%q was removed from your Hardcover shelves.", r.title), "code", "HCS-170", "hcBook", r.book)
				} else {
					slog.Info(fmt.Sprintf("%q was not removed from Hardcover: its shelf entry changed meanwhile.", r.title), "code", "HCS-171", "hcBook", r.book)
				}
			}
			return err
		})
	})
}

// leaveUpNextFor takes a book being removed from the shelves off the Up next
// lists too: Hardcover keeps list entries of a deleted shelf entry (checked
// live 2026-12-26).
func (s *Service) leaveUpNextFor(ctx context.Context, r removal) error {
	lists, err := s.upNextLists(ctx)
	if err != nil {
		return err
	}
	for _, id := range lists {
		var listed bool
		if err := s.Store.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM hc_list_books WHERE list_id = ? AND hc_book_id = ?)`, id, r.book).Scan(&listed); err != nil {
			return err
		}
		if !listed {
			continue
		}
		e := upNextEntry{listID: id, hcBookID: r.book, title: r.title, why: "removed from shelves"}
		if err := s.Store.R.QueryRowContext(ctx, `SELECT name FROM hc_lists WHERE id = ?`, id).Scan(&e.list); err != nil {
			return err
		}
		if err := s.leaveList(ctx, e); err != nil {
			return err
		}
	}
	return nil
}
