package hardcover

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// onList puts a book on a list, on the fake Hardcover and in the cache.
func (f *syncFixture) onList(t *testing.T, listID, hcID int64) {
	t.Helper()
	f.shelf.mu.Lock()
	if f.shelf.lists == nil {
		f.shelf.lists = map[int64]fakeListBook{}
	}
	f.shelf.nextID++
	f.shelf.lists[f.shelf.nextID] = fakeListBook{listID, hcID}
	f.shelf.mu.Unlock()
	execSQL(t, f.st, `INSERT INTO hc_list_books (list_id, hc_book_id, position) VALUES (?, ?, ?)`, listID, hcID, hcID)
}

// lists shows what is on each list, on Hardcover and in the cache, as "list:book".
func (f *syncFixture) listed(t *testing.T) (remote, cached string) {
	t.Helper()
	var r, c []string
	for _, l := range []int64{10, 11, 12} {
		for b := int64(100); b < 110; b++ {
			f.shelf.mu.Lock()
			for _, lb := range f.shelf.lists {
				if lb == (fakeListBook{l, b}) {
					r = append(r, fmt.Sprintf("%d:%d", l, b))
				}
			}
			f.shelf.mu.Unlock()
			if count(t, f.st, fmt.Sprintf(`SELECT count(*) FROM hc_list_books WHERE list_id = %d AND hc_book_id = %d`, l, b)) > 0 {
				c = append(c, fmt.Sprintf("%d:%d", l, b))
			}
		}
	}
	return strings.Join(r, " "), strings.Join(c, " ")
}

func (f *syncFixture) expectLists(t *testing.T, label, want string) {
	t.Helper()
	if r, c := f.listed(t); r != want || c != want {
		t.Errorf("%s: Hardcover has %q, the cache %q, want %q", label, r, c, want)
	}
}

func upNextFixture(t *testing.T) *syncFixture {
	f := newSyncFixture(t)
	execSQL(t, f.st, `INSERT INTO hc_lists (id, name, own, books_count, fetched_at) VALUES (10, 'Up Next', 1, 3, ?1), (11, 'Favourites', 1, 1, ?1), (12, 'Up next', 0, 1, ?1)`, t0)
	for id := int64(1); id <= 3; id++ {
		f.linked(t, id, 99+id, 200)
		f.shelve(t, 99+id, hcEntry{status: 1, at: t0})
		f.agreed(t, id, 99+id, map[string]string{"status": "want", "progress": "", "rating": "", "started": "", "finished": ""})
		f.setLocal(t, id, libState{status: "want"}, t0)
	}
	f.drain(t)
	return f
}

// Once a book is being read it leaves the user's own Up next list, after the
// status went out; other lists, other people's and other books stay.
func TestStartedBookLeavesUpNext(t *testing.T) {
	f := upNextFixture(t)
	for _, e := range [][2]int64{{10, 100}, {10, 101}, {11, 100}, {12, 100}} {
		f.onList(t, e[0], e[1])
	}
	f.drain(t)
	f.expectLists(t, "nothing started", "10:100 10:101 11:100 12:100")

	f.setLocal(t, 1, libState{status: "reading", started: noon(19)}, time.Now())
	f.drain(t)
	f.expectLists(t, "started", "10:101 11:100 12:100")
	if ub := f.remote(100); ub.Status != 2 {
		t.Errorf("status on Hardcover %d, want reading", ub.Status)
	}
	if n := count(t, f.st, `SELECT books_count FROM hc_lists WHERE id = 10`); n != 1 {
		t.Errorf("the list counts %d books", n)
	}
	if n := count(t, f.st, `SELECT count(*) FROM hc_sync_log WHERE field = 'list' AND book_id = 1 AND old_value = 'Up Next' AND outcome = 'done'`); n != 1 {
		t.Errorf("%d history entries, want 1", n)
	}

	// Not put back, and no more requests.
	f.setLocal(t, 1, libState{status: "want"}, time.Now())
	f.drain(t)
	f.expectLists(t, "unread again", "10:101 11:100 12:100")
	if f.shelf.calls["BookServerListBookIds"] != 1 || f.shelf.calls["BookServerDeleteListBook"] != 1 {
		t.Errorf("calls: %v", f.shelf.calls)
	}
}

// Reading started on Hardcover counts too, also for a book that is not in
// the library (an audiobook); for a library book the library's status does.
func TestStartedOnHardcoverLeavesUpNext(t *testing.T) {
	f := upNextFixture(t)
	f.shelve(t, 105, hcEntry{status: 2, started: "2026-12-19", at: t0})
	f.onList(t, 10, 105)
	f.onList(t, 10, 101)
	execSQL(t, f.st, `UPDATE hc_user_books SET status = 'reading' WHERE hc_book_id = 101`) // the library says want
	f.drain(t)
	f.expectLists(t, "after", "10:101")
}

// A refusal leaves the book on the list and is tried again after a while; an
// entry already gone on Hardcover is only dropped from the cache.
func TestUpNextRetriesAndCatchesUp(t *testing.T) {
	f := upNextFixture(t)
	f.onList(t, 10, 100)
	f.setLocal(t, 1, libState{status: "reading"}, time.Now())
	f.shelf.failLists = true
	f.drain(t)
	f.drain(t)
	f.expectLists(t, "refused", "10:100")
	if n := f.shelf.calls["BookServerListBookIds"]; n != 1 {
		t.Errorf("asked %d times, want once until the wait is over", n)
	}
	if f.svc.upNextRetry.Before(now()) {
		t.Error("no wait after a failure")
	}
	f.shelf.failLists = false
	f.svc.upNextRetry = time.Time{}
	f.drain(t)
	f.expectLists(t, "tried again", "")

	execSQL(t, f.st, `INSERT INTO hc_list_books (list_id, hc_book_id, position) VALUES (10, 100, 0)`)
	f.drain(t)
	f.expectLists(t, "only the cache had it", "")
	if n := count(t, f.st, `SELECT count(*) FROM hc_sync_log WHERE field = 'list'`); n != 1 {
		t.Errorf("%d history entries, want 1", n)
	}
}

// With the sync off, or before the account's shelf is fetched, lists are left alone.
func TestUpNextNeedsTheSync(t *testing.T) {
	f := upNextFixture(t)
	f.onList(t, 10, 100)
	execSQL(t, f.st, `UPDATE reading_states SET status = 'reading' WHERE book_id = 1`)
	ctx := context.Background()
	st, _ := f.svc.SyncSettings(ctx)
	st.Enabled = false
	if _, err := f.svc.SetSyncSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	f.svc.syncRound(ctx, now().Add(time.Hour), time.Time{})
	f.svc.updateState(ctx, func(st *syncState) { st.CacheToken = "other account" })
	f.drain(t)
	f.expectLists(t, "left alone", "10:100")
	if f.shelf.calls["BookServerDeleteListBook"] != 0 {
		t.Error("removed from a list")
	}
}
