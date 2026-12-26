package hardcover

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"bookserver/internal/store/dbq"
)

// Putting a book on the user's own "Up next" list, or taking it off, by hand
// (owner, 2026-12-26). The press is stored first (hc_up_next_queue) and sent
// right after, so it survives Hardcover being away and a book that is not
// linked yet. Like a highlight sent by hand it does not depend on the sync
// rules. A book being read is not up next (upnext.go), so it cannot be added,
// and one that is started while it waits is not sent any more.

var (
	// ErrNoUpNextList: the account has no own list with the name (isUpNext).
	ErrNoUpNextList = errors.New("there is no list called “Up next” on your Hardcover account; make one there, then use Fetch from Hardcover in the settings")
	// ErrBeingRead: a book being read is taken off Up next, so it cannot go on.
	ErrBeingRead = errors.New("this book is being read, so it is not up next")
)

// What a press still waits for.
const (
	WaitLink      = "link"      // the book is not linked to Hardcover yet
	WaitHardcover = "hardcover" // Hardcover did not take it; it is tried again
)

// UpNextState is what a book's Up next button shows.
type UpNextState struct {
	On        bool   // on the list, or about to be
	Available bool   // pressing the button can do something
	Waiting   string // "", WaitLink or WaitHardcover
}

// upNextRow is a book as the Up next button needs it.
type upNextRow struct {
	hcID     sql.NullInt64
	status   string
	listed   bool          // on one of the lists, as cached
	wanted   sql.NullInt64 // the waiting press, if any
	attempts int64
}

func (s *Service) upNextRow(ctx context.Context, bookID int64) (upNextRow, error) {
	var r upNextRow
	err := s.Store.R.QueryRowContext(ctx, `SELECT b.hardcover_id, COALESCE(rs.status, 'want'), w.wanted, COALESCE(w.attempts, 0)
		FROM books b LEFT JOIN reading_states rs ON rs.book_id = b.id
		LEFT JOIN hc_up_next_queue w ON w.book_id = (SELECT q.book_id FROM hc_up_next_queue q JOIN books x ON x.id = q.book_id
			WHERE x.id = b.id OR x.hardcover_id = b.hardcover_id LIMIT 1)
		WHERE b.id = ?`, bookID).Scan(&r.hcID, &r.status, &r.wanted, &r.attempts)
	if err != nil || !r.hcID.Valid {
		return r, err
	}
	lists, err := s.upNextLists(ctx)
	if err != nil {
		return r, err
	}
	for _, l := range lists {
		if r.listed {
			break
		}
		if err := s.Store.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM hc_list_books WHERE list_id = ? AND hc_book_id = ?)`,
			l, r.hcID.Int64).Scan(&r.listed); err != nil {
			return r, err
		}
	}
	return r, nil
}

// UpNext tells whether a book is on Up next (sql.ErrNoRows: no such book).
func (s *Service) UpNext(ctx context.Context, bookID int64) (UpNextState, error) {
	r, err := s.upNextRow(ctx, bookID)
	if err != nil {
		return UpNextState{}, err
	}
	st := UpNextState{On: r.listed}
	if r.wanted.Valid {
		st.On = r.wanted.Int64 == 1
		switch {
		case !r.hcID.Valid:
			st.Waiting = WaitLink
		case r.attempts > 0 || s.state(ctx).TokenRejected:
			st.Waiting = WaitHardcover
		}
	}
	if r.status == "reading" && r.wanted.Int64 == 1 {
		st.On, st.Waiting = r.listed, "" // started while it waited: it is not sent any more
	}
	st.Available = s.Client.HasToken() && (st.On || r.status != "reading")
	return st, nil
}

// SetUpNext puts a book on Up next or takes it off, and sends that to
// Hardcover in the background.
func (s *Service) SetUpNext(ctx context.Context, bookID int64, on bool) (UpNextState, error) {
	r, err := s.upNextRow(ctx, bookID)
	if err != nil {
		return UpNextState{}, err
	}
	if !s.Client.HasToken() {
		return UpNextState{}, ErrNoToken
	}
	if on {
		if r.status == "reading" {
			return UpNextState{}, ErrBeingRead
		}
		// Before the first fetch of the lists it is not known; then it waits.
		if lists, err := s.upNextLists(ctx); err != nil {
			return UpNextState{}, err
		} else if len(lists) == 0 && s.cacheReady(ctx) {
			return UpNextState{}, ErrNoUpNextList
		}
	}
	if r.wanted.Valid || r.listed != on {
		wanted := boolInt(on)
		err := s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
			// The newest press counts, also between two library books that
			// share a Hardcover book.
			if _, err := tx.ExecContext(ctx, `DELETE FROM hc_up_next_queue WHERE book_id <> ?1
				AND book_id IN (SELECT x.id FROM books x JOIN books b ON b.id = ?1 WHERE x.hardcover_id = b.hardcover_id)`, bookID); err != nil {
				return err
			}
			if !on && !r.hcID.Valid {
				_, err := tx.ExecContext(ctx, `DELETE FROM hc_up_next_queue WHERE book_id = ?`, bookID)
				return err // nothing was sent yet
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO hc_up_next_queue (book_id, wanted, next_at) VALUES (?, ?, ?)
				ON CONFLICT (book_id) DO UPDATE SET wanted = excluded.wanted, next_at = excluded.next_at,
					change_no = change_no + 1, attempts = 0, last_error = NULL`, bookID, wanted, now())
			return err
		})
		if err != nil {
			return UpNextState{}, err
		}
		s.publish(Event{What: "upNext", BookIDs: []int64{bookID}})
		s.wake()
	}
	return s.UpNext(ctx, bookID)
}

type upNextWish struct {
	bookID, hcBookID int64
	wanted           bool
	changeNo         int64
	attempts         int
	title, status    string
}

// sendUpNext sends the waiting presses of linked books. What fails is tried
// again later, with the queue's backoff.
func (s *Service) sendUpNext(ctx context.Context) {
	if !s.Client.HasToken() || s.state(ctx).TokenRejected {
		return
	}
	if ws, err := s.dueUpNext(ctx); err == nil && len(ws) == 0 {
		return // most rounds end here, without waiting for a running sync
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	ctx, fp := s.Client.Pin(ctx)
	if !s.cacheReadyFor(ctx, fp) {
		return
	}
	ws, err := s.dueUpNext(ctx)
	if err != nil {
		slog.WarnContext(ctx, "Could not read the books waiting for your Up next list", "code", "HCS-904", "err", err)
		return
	}
	for _, w := range ws {
		if w.wanted && w.status == "reading" {
			err = nil // started meanwhile
		} else {
			err = s.sendWish(ctx, w)
		}
		if errors.Is(err, ErrAccountChanged) || ctx.Err() != nil {
			return
		}
		if err == nil {
			// Unless the button was pressed again meanwhile.
			_, err = s.Store.W.ExecContext(ctx, `DELETE FROM hc_up_next_queue WHERE book_id = ? AND change_no = ?`, w.bookID, w.changeNo)
			if err != nil {
				slog.WarnContext(ctx, "Could not clear a book that went to your Up next list", "code", "HCS-905", "book", w.bookID, "err", err)
			}
		} else {
			slog.WarnContext(ctx, "Could not change your Up next list on Hardcover; it will be tried again later", "code", "HCS-231", "book", w.bookID, "err", err)
			if _, e := s.Store.W.ExecContext(ctx, `UPDATE hc_up_next_queue SET attempts = attempts + 1, next_at = ?, last_error = ?
				WHERE book_id = ? AND change_no = ?`, now().Add(backoff(w.attempts+1)), err.Error(), w.bookID, w.changeNo); e != nil {
				slog.WarnContext(ctx, "Could not plan another try for your Up next list", "code", "HCS-906", "book", w.bookID, "err", e)
			}
			if isAccountError(err) {
				s.failState(ctx, err)
				s.publish(Event{What: "upNext", BookIDs: []int64{w.bookID}})
				return
			}
		}
		s.publish(Event{What: "upNext", BookIDs: []int64{w.bookID}})
	}
}

// dueUpNext are the presses that can go out now.
func (s *Service) dueUpNext(ctx context.Context) ([]upNextWish, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT q.book_id, b.hardcover_id, q.wanted, q.change_no, q.attempts, b.title, COALESCE(rs.status, 'want')
		FROM hc_up_next_queue q JOIN books b ON b.id = q.book_id LEFT JOIN reading_states rs ON rs.book_id = b.id
		WHERE b.hardcover_id IS NOT NULL AND q.next_at <= ? ORDER BY q.next_at, q.book_id`, now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []upNextWish
	for rows.Next() {
		var w upNextWish
		if err := rows.Scan(&w.bookID, &w.hcBookID, &w.wanted, &w.changeNo, &w.attempts, &w.title, &w.status); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// sendWish puts the book on the first Up next list, the one the home widget
// shows, or takes it off all of them.
func (s *Service) sendWish(ctx context.Context, w upNextWish) error {
	lists, err := s.upNextLists(ctx)
	if err != nil {
		return err
	}
	if w.wanted && len(lists) == 0 {
		return ErrNoUpNextList
	}
	for _, id := range lists {
		e := upNextEntry{listID: id, hcBookID: w.hcBookID, bookID: w.bookID, title: w.title, why: "by hand"}
		if err := s.Store.R.QueryRowContext(ctx, `SELECT name FROM hc_lists WHERE id = ?`, id).Scan(&e.list); err != nil {
			return err
		}
		if w.wanted {
			return s.joinList(ctx, e)
		}
		if err := s.leaveList(ctx, e); err != nil {
			return err
		}
	}
	return nil
}

// joinList adds one book to a list on Hardcover, then to the cache.
func (s *Service) joinList(ctx context.Context, e upNextEntry) error {
	pos, err := s.Client.InsertListBook(ctx, e.listID, e.hcBookID)
	if err != nil {
		return err
	}
	if err := s.changeCachedList(ctx, e.listID, `INSERT OR REPLACE INTO hc_list_books (list_id, hc_book_id, position) VALUES (?, ?, ?)`,
		e.listID, e.hcBookID, pos); err != nil {
		return err
	}
	c := e.change("done")
	c.From, c.To = "", e.list
	s.writeLog(ctx, []SyncChange{c})
	return nil
}

// changeCachedList changes a cached list the way it was just changed on
// Hardcover, and counts its books again. A refresh that asked Hardcover
// before that does not undo it (listWritten, saveLists).
func (s *Service) changeCachedList(ctx context.Context, listID int64, query string, args ...any) error {
	err := s.commitFor(ctx, func() error {
		return s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, query, args...); err != nil {
				return err
			}
			s.listWritten.Store(listID, now())
			_, err := tx.ExecContext(ctx, `UPDATE hc_lists SET books_count = (SELECT count(*) FROM hc_list_books WHERE list_id = ?1) WHERE id = ?1`, listID)
			return err
		})
	})
	if err == nil {
		s.publish(Event{What: "lists", ListIDs: []int64{listID}})
	}
	return err
}

const mInsertListBook = `mutation BookServerInsertListBook($listId: Int!, $bookId: Int!) {
  insert_list_book(object: {list_id: $listId, book_id: $bookId}) { id list_book { position } }
}`

// InsertListBook puts a book at the end of a list and returns its position.
// For a book already on the list Hardcover answers with that entry and adds
// nothing (checked live 2026-12-26), so repeating it is safe.
func (c *Client) InsertListBook(ctx context.Context, listID, bookID int64) (int64, error) {
	var out struct {
		R struct {
			ID       *flexInt `json:"id"`
			ListBook *struct {
				Position flexInt `json:"position"`
			} `json:"list_book"`
		} `json:"insert_list_book"`
	}
	if err := c.Do(ctx, Interactive, "BookServerInsertListBook", mInsertListBook, map[string]any{"listId": listID, "bookId": bookID}, &out); err != nil {
		return 0, err
	}
	if out.R.ID == nil || out.R.ListBook == nil {
		return 0, errors.New("hardcover: did not add the book to the list")
	}
	return int64(out.R.ListBook.Position), nil
}
