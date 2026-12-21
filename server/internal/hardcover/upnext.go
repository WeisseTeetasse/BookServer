package hardcover

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"bookserver/internal/store/dbq"
)

// A book being read is not up next any more (owner, 2026-12-19): it is taken
// off the user's own Hardcover lists called "Up next" (isUpNext), wherever
// the reading began: here, on a Kobo or on Hardcover, owned or not. It is not
// put back when the status changes again. It follows the status rule: only
// while statuses go to Hardcover. What leaves which list is decided in one
// place (upNextLeavers), for the sync and for its preview.

// isUpNext reports whether books may be taken off an own list of this name:
// "Up next" whatever the case and spaces, and nothing more ("Up next archive"
// is another list). The home widget's choice of a list to show is looser
// (upNextLike) and must never decide what is written.
func isUpNext(name string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(name), ""), "upnext")
}

type upNextEntry struct {
	listID, hcBookID, bookID int64 // bookID 0: not in the library
	list, title              string
	wait                     string // what must happen first ("": nothing, it can go now)
}

const (
	waitPush = "after its status is compared and sent"
	waitPull = "after its status is taken over"
)

// upNextLeavers lists the books to take off the Up next lists under these
// rules, from the cache; it changes nothing and asks Hardcover nothing. For a
// library book the library's status counts, or the one a sync is about to
// take over (pulled, by book id); it leaves only once it was compared with
// Hardcover (it has left the queue). Books that still have to wait are listed
// with the reason.
func (s *Service) upNextLeavers(ctx context.Context, st SyncSettings, pulled map[int64]string) ([]upNextEntry, error) {
	if st.Status != DirBoth && st.Status != DirTo {
		return nil, nil
	}
	ids, err := s.upNextLists(ctx)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	// Only the Up next lists' books are read: other own lists can be long.
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.Store.R.QueryContext(ctx, `SELECT l.id, l.name, lb.hc_book_id, COALESCE(b.id, 0), COALESCE(b.title, hb.title, ''),
			COALESCE(CASE WHEN b.id IS NULL THEN ub.status ELSE r.status END, ''),
			EXISTS (SELECT 1 FROM hc_sync_queue q WHERE q.book_id = b.id)
		FROM hc_lists l JOIN hc_list_books lb ON lb.list_id = l.id
		LEFT JOIN hc_books hb ON hb.id = lb.hc_book_id
		LEFT JOIN books b ON b.hardcover_id = lb.hc_book_id AND NOT EXISTS (SELECT 1 FROM secondary_editions se WHERE se.book_id=b.id)
		LEFT JOIN reading_states r ON r.book_id = b.id
		LEFT JOIN hc_user_books ub ON ub.hc_book_id = lb.hc_book_id
		WHERE l.own = 1 AND NOT EXISTS (SELECT 1 FROM hc_removals r WHERE r.hc_book_id=lb.hc_book_id)
          AND l.id IN (?`+strings.Repeat(", ?", len(ids)-1)+`)
		ORDER BY l.id, lb.position, lb.hc_book_id, b.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []upNextEntry
	for rows.Next() {
		var e upNextEntry
		var status string
		var queued bool
		if err := rows.Scan(&e.listID, &e.list, &e.hcBookID, &e.bookID, &e.title, &status, &queued); err != nil {
			return nil, err
		}
		if queued {
			e.wait = waitPush
		}
		if to, ok := pulled[e.bookID]; ok {
			status, e.wait = to, waitPull
		}
		if status != "reading" {
			continue
		}
		// Two library books can share a Hardcover book: one entry, gone as
		// soon as one of them can go.
		if n := len(out); n > 0 && out[n-1].listID == e.listID && out[n-1].hcBookID == e.hcBookID {
			if out[n-1].wait != "" && e.wait == "" {
				out[n-1] = e
			}
			continue
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// upNextLists are the ids of the own lists books may be taken off (isUpNext).
func (s *Service) upNextLists(ctx context.Context) ([]int64, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT id, name FROM hc_lists WHERE own = 1 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		if isUpNext(name) {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

// change is the entry as a line of the preview or the history.
func (e upNextEntry) change(outcome string) SyncChange {
	msg := "started reading"
	if e.wait != "" {
		msg += "; " + e.wait
	}
	return SyncChange{BookID: e.bookID, HCBookID: e.hcBookID, Title: e.title, Field: "list",
		Direction: DirTo, From: e.list, Outcome: outcome, Message: msg}
}

// pulledStatuses are the statuses these planned changes take over from
// Hardcover, by library book. A book taken off the Hardcover shelves ("")
// keeps its status here.
func pulledStatuses(cs []SyncChange) map[int64]string {
	out := map[int64]string{}
	for _, c := range cs {
		if c.Field == "status" && c.Direction == DirFrom && c.Outcome == "planned" && c.To != "" {
			out[c.BookID] = c.To
		}
	}
	return out
}

// leaveUpNext takes started books off the Up next lists. The caller holds
// syncMu and pinned ctx to the account (drain). What fails is tried again
// later with the queue's backoff.
func (s *Service) leaveUpNext(ctx context.Context, st SyncSettings) {
	if !st.Enabled || now().Before(s.upNextRetry) {
		return
	}
	es, err := s.upNextLeavers(ctx, st, nil)
	es = slices.DeleteFunc(es, func(e upNextEntry) bool { return e.wait != "" })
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
		s.writeLog(ctx, []SyncChange{e.change("done")})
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
