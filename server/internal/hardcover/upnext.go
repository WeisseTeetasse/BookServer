package hardcover

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strconv"

	"bookserver/internal/store/dbq"
)

// A book being read is not up next any more (owner, 2026-12-19): it is taken
// off the user's own Hardcover lists called "Up next" (upNextName), wherever
// the reading began: here, on a Kobo or on Hardcover, owned or not. It is not
// put back when the status changes again.

type upNextEntry struct {
	listID, hcBookID, bookID int64
	list, title              string
}

// startedUpNext lists the books being read that the cache has on such a
// list. For a library book the library's status counts, once it was compared
// with Hardcover (it has left the queue).
func (s *Service) startedUpNext(ctx context.Context) ([]upNextEntry, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT l.id, l.name, lb.hc_book_id, COALESCE(min(b.id), 0), COALESCE(b.title, hb.title, '')
		FROM hc_lists l JOIN hc_list_books lb ON lb.list_id = l.id
		LEFT JOIN hc_books hb ON hb.id = lb.hc_book_id
		LEFT JOIN books b ON b.hardcover_id = lb.hc_book_id
		LEFT JOIN reading_states r ON r.book_id = b.id
		LEFT JOIN hc_user_books ub ON ub.hc_book_id = lb.hc_book_id
		WHERE l.own = 1 AND CASE WHEN b.id IS NULL THEN ub.status ELSE r.status END = 'reading'
			AND NOT EXISTS (SELECT 1 FROM hc_sync_queue q WHERE q.book_id = b.id)
		GROUP BY l.id, lb.hc_book_id ORDER BY l.id, lb.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []upNextEntry
	for rows.Next() {
		var e upNextEntry
		if err := rows.Scan(&e.listID, &e.list, &e.hcBookID, &e.bookID, &e.title); err != nil {
			return nil, err
		}
		if upNextName.MatchString(e.list) {
			out = append(out, e)
		}
	}
	return out, rows.Err()
}

// leaveUpNext takes started books off the Up next lists. The caller holds
// syncMu and pinned ctx to the account (drain). What fails is tried again
// later with the queue's backoff.
func (s *Service) leaveUpNext(ctx context.Context) {
	if now().Before(s.upNextRetry) {
		return
	}
	es, err := s.startedUpNext(ctx)
	if err == nil && len(es) == 0 {
		return
	}
	for _, e := range es {
		if err = s.leaveList(ctx, e); err != nil {
			break
		}
	}
	if err == nil {
		s.upNextFails = 0
		s.publish(Event{What: "sync"})
		return
	}
	if errors.Is(err, ErrAccountChanged) || ctx.Err() != nil {
		return
	}
	s.upNextFails++
	s.upNextRetry = now().Add(backoff(s.upNextFails))
	if isAccountError(err) {
		s.failState(ctx, err)
	} else {
		slog.WarnContext(ctx, "Could not take a started book off your Up next list on Hardcover; it will be tried again later", "code", "HCS-230", "err", err)
	}
}

// leaveList removes one book from a list on Hardcover, then from the cache.
func (s *Service) leaveList(ctx context.Context, e upNextEntry) error {
	ids, err := s.Client.ListBookIDs(ctx, e.listID, e.hcBookID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.Client.DeleteListBook(ctx, id); err != nil {
			return err
		}
	}
	err = s.commitFor(ctx, func() error {
		return s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM hc_list_books WHERE list_id = ? AND hc_book_id = ?`, e.listID, e.hcBookID); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `UPDATE hc_lists SET books_count = (SELECT count(*) FROM hc_list_books WHERE list_id = ?1) WHERE id = ?1`, e.listID)
			return err
		})
	})
	if err != nil {
		return err
	}
	s.publish(Event{What: "lists", ListIDs: []int64{e.listID}})
	if len(ids) > 0 { // else it was off the list already, only the cache was behind
		s.writeLog(ctx, []SyncChange{{BookID: e.bookID, HCBookID: e.hcBookID, Title: e.title, Field: "list",
			Direction: DirTo, From: e.list, Outcome: "done", Message: "started reading"}})
	}
	return nil
}

const qListBookIDs = `query BookServerListBookIds($listId: Int!, $bookId: Int!) {
  list_books(where: {list_id: {_eq: $listId}, book_id: {_eq: $bookId}}) { id }
}`

const mDeleteListBook = `mutation BookServerDeleteListBook($id: Int!) {
  delete_list_book(id: $id) { id }
}`

// ListBookIDs returns the entries of a book on a list (none: not on it).
func (c *Client) ListBookIDs(ctx context.Context, listID, bookID int64) ([]int64, error) {
	var out struct {
		ListBooks []struct {
			ID flexInt `json:"id"`
		} `json:"list_books"`
	}
	if err := c.Do(ctx, Background, "BookServerListBookIds", qListBookIDs, map[string]any{"listId": listID, "bookId": bookID}, &out); err != nil {
		return nil, err
	}
	var ids []int64
	for _, b := range out.ListBooks {
		ids = append(ids, int64(b.ID))
	}
	return ids, nil
}

// DeleteListBook takes one entry off a list, by the entry's id.
func (c *Client) DeleteListBook(ctx context.Context, id int64) error {
	var out struct {
		R struct {
			ID *flexInt `json:"id"`
		} `json:"delete_list_book"`
	}
	if err := c.Do(ctx, Background, "BookServerDeleteListBook", mDeleteListBook, map[string]any{"id": id}, &out); err != nil {
		return err
	}
	if out.R.ID == nil {
		return errors.New("hardcover: did not remove list entry " + strconv.FormatInt(id, 10))
	}
	return nil
}
