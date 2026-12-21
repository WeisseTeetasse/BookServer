package hardcover

import (
	"context"
	"fmt"
	"slices"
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

// listLines are the preview's lines about lists under the rules as changed,
// as "library book/Hardcover book title: list, message". previewed (book -1:
// none) fails if previewing wrote or asked anything.
func (f *syncFixture) listLines(t *testing.T, change func(*SyncSettings)) []string {
	t.Helper()
	f.previewed(t, -1, change)
	st, err := f.svc.SyncSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(&st)
	}
	cs, err := f.svc.SyncPreview(context.Background(), &st)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, c := range cs {
		if c.Field != "list" {
			continue
		}
		if c.Direction != DirTo || c.Outcome != "planned" || c.To != "" {
			t.Errorf("list change %+v", c)
		}
		out = append(out, fmt.Sprintf("%d/%d %s: %s, %s", c.BookID, c.HCBookID, c.Title, c.From, c.Message))
	}
	return out
}

// sentToLists checks which list entries were looked up and removed on Hardcover.
func (f *syncFixture) sentToLists(t *testing.T, label string, want ...string) {
	t.Helper()
	f.shelf.mu.Lock()
	defer f.shelf.mu.Unlock()
	if !slices.Equal(f.shelf.listAsked, want) || !slices.Equal(f.shelf.listDeleted, want) {
		t.Errorf("%s: looked up %q, removed %q, want %q", label, f.shelf.listAsked, f.shelf.listDeleted, want)
	}
}

func TestIsUpNext(t *testing.T) {
	for name, want := range map[string]bool{
		"Up next": true, "Up Next": true, "UpNext": true, " up  next ": true, "UP\tNEXT": true,
		"Up next archive": false, "Not up next": false, "Upnext 2027": false, "Up next!": false, "Next up": false, "Next": false, "": false,
	} {
		if got := isUpNext(name); got != want {
			t.Errorf("isUpNext(%q) = %v", name, got)
		}
	}
}

// Only own lists called exactly "Up next" are written to; the preview names
// the same ones. An archive, other names and followed lists stay.
func TestUpNextWritesOnlyToExactNames(t *testing.T) {
	f := upNextFixture(t)
	execSQL(t, f.st, `INSERT INTO hc_lists (id, name, own, fetched_at) VALUES (20, 'Up next archive', 1, ?1), (21, 'Not up next', 1, ?1),
		(22, 'UpNext', 1, ?1), (23, ' up  next ', 1, ?1), (24, 'Upnext 2027', 1, ?1), (25, 'upnext', 0, ?1)`, t0)
	execSQL(t, f.st, `UPDATE reading_states SET status = 'reading' WHERE book_id = 1`)
	f.drain(t) // the status is out
	lists := []int64{10, 11, 12, 20, 21, 22, 23, 24, 25}
	for _, l := range lists {
		f.onList(t, l, 100)
	}
	wantLines(t, "preview", f.listLines(t, nil), "1/100 Book 1: Up Next, started reading",
		"1/100 Book 1: UpNext, started reading", "1/100 Book 1:  up  next , started reading")
	f.drain(t)
	f.sentToLists(t, "sync", "10:100", "22:100", "23:100")
	if n := count(t, f.st, `SELECT count(*) FROM hc_list_books WHERE list_id IN (11, 12, 20, 21, 24, 25)`); n != 6 {
		t.Errorf("%d other lists still have the book in the cache, want 6", n)
	}
	wantLines(t, "preview afterwards", f.listLines(t, nil))
}

// Taking books off a list follows the status rule, in the preview as in the sync.
func TestUpNextFollowsStatusRule(t *testing.T) {
	for dir, allowed := range map[string]bool{DirBoth: true, DirTo: true, DirFrom: false, DirOff: false} {
		t.Run(dir, func(t *testing.T) {
			f := upNextFixture(t)
			f.shelve(t, 105, hcEntry{status: 2, at: t0}) // only on Hardcover
			f.setLocal(t, 1, libState{status: "reading"}, time.Now())
			f.drain(t)
			f.onList(t, 10, 100)
			f.onList(t, 10, 105)
			rule := func(s *SyncSettings) { s.Status = dir }
			lines := len(f.listLines(t, rule))
			f.rules(t, rule)
			f.drain(t)
			if allowed {
				f.sentToLists(t, "sync", "10:100", "10:105")
			} else {
				f.sentToLists(t, "sync")
			}
			if (lines == 2) != allowed || (lines == 0) == allowed {
				t.Errorf("%d list lines in the preview, allowed %v", lines, allowed)
			}
		})
	}
}

// The preview lists a book that is only on Hardcover (no library book), and
// the sync then does what it listed.
func TestPreviewListsHardcoverOnlyUpNext(t *testing.T) {
	f := upNextFixture(t)
	f.shelve(t, 105, hcEntry{status: 2, at: t0})
	execSQL(t, f.st, `INSERT INTO hc_books (id, title, fetched_at) VALUES (105, 'Audiobook', ?) ON CONFLICT (id) DO UPDATE SET title = excluded.title`, t0)
	f.onList(t, 10, 105)
	f.onList(t, 10, 101) // want to read
	// Also under rules being tried while the sync is off.
	wantLines(t, "sync off", f.listLines(t, func(s *SyncSettings) { s.Enabled = false }), "0/105 Audiobook: Up Next, started reading")
	wantLines(t, "preview", f.listLines(t, nil), "0/105 Audiobook: Up Next, started reading")
	f.drain(t)
	f.sentToLists(t, "sync", "10:105")
	f.expectLists(t, "sync", "10:101")
}

// A book still in the queue stays on the list until its status went out; the
// preview says so.
func TestQueuedBookWaitsToLeaveUpNext(t *testing.T) {
	f := upNextFixture(t)
	f.onList(t, 10, 100)
	f.setLocal(t, 1, libState{status: "reading"}, time.Now())
	line := "1/100 Book 1: Up Next, started reading; after its status is compared and sent"
	wantLines(t, "queued", f.listLines(t, nil), line)

	// Not due yet (waiting after a failure): the round leaves the list alone.
	execSQL(t, f.st, `UPDATE hc_sync_queue SET next_at = ? WHERE book_id = 1`, now().Add(24*time.Hour))
	f.drain(t)
	f.sentToLists(t, "while queued")
	f.expectLists(t, "while queued", "10:100")
	wantLines(t, "still queued", f.listLines(t, nil), line)

	execSQL(t, f.st, `UPDATE hc_sync_queue SET next_at = ? WHERE book_id = 1`, now())
	f.drain(t)
	f.sentToLists(t, "sent", "10:100")
	wantLines(t, "sent", f.listLines(t, nil))
}

// The status that counts is the one after the sync: Reading taken over from
// Hardcover in the same run takes the book off, and a book no longer being
// read there stays. Both as the sync then does.
func TestPreviewUpNextUsesStatusAfterSync(t *testing.T) {
	f := upNextFixture(t)
	agreed := kv{"status": "reading", "progress": "", "rating": "", "started": "", "finished": ""}
	f.linked(t, 4, 103, 200)
	f.shelve(t, 103, hcEntry{status: 2, at: t0})
	f.agreed(t, 4, 103, agreed)
	f.setLocal(t, 4, libState{status: "reading"}, t0)
	f.drain(t)
	f.onList(t, 10, 101)
	f.onList(t, 10, 103)
	later := time.Now().Add(time.Hour).UTC()
	for hc, to := range map[int64]struct {
		id   int
		name string
	}{101: {2, "reading"}, 103: {1, "want"}} {
		f.onHardcover(hc, func(ub *fakeUB) { ub.Status, ub.At = to.id, later })
		execSQL(t, f.st, `UPDATE hc_user_books SET status = ?, remote_updated_at = ? WHERE hc_book_id = ?`, to.name, later, hc)
	}
	wantLines(t, "preview", f.listLines(t, nil), "2/101 Book 2: Up Next, started reading; after its status is taken over")
	wantLines(t, "only Read is taken over", f.listLines(t, func(s *SyncSettings) { s.StatusFromHardcover = "readOnly" }),
		"4/103 Book 4: Up Next, started reading")

	if err := f.svc.queueAllLinked(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.drain(t)
	f.sentToLists(t, "sync", "10:101")
	f.expectLists(t, "sync", "10:103")
}

// Only the first linked copy can cause a shelf write, even if it is waiting.
func TestUpNextTwoCopies(t *testing.T) {
	f := upNextFixture(t)
	f.linked(t, 4, 100, 200)
	f.setLocal(t, 4, libState{status: "want"}, t0)
	execSQL(t, f.st, `UPDATE reading_states SET status = 'reading' WHERE book_id IN (1, 4)`)
	f.onList(t, 10, 100)
	execSQL(t, f.st, `DELETE FROM hc_sync_queue WHERE book_id = 4`)
	wantLines(t, "preview", f.listLines(t, nil), "1/100 Book 1: Up Next, started reading; "+waitPush)
}

// Only the Up next lists' books are read (pass 5): a long unrelated own list,
// even one with started books and a row that cannot be read at all, changes
// nothing in what leaves, waits or is sent, in the preview as in the sync.
func TestUpNextReadsOnlyUpNextLists(t *testing.T) {
	f := upNextFixture(t)
	execSQL(t, f.st, `UPDATE reading_states SET status = 'reading' WHERE book_id IN (1, 2)`)
	f.drain(t) // book 1 and 2 are out; book 2 is queued again below
	f.onList(t, 10, 100)
	f.onList(t, 10, 101)
	f.onList(t, 10, 102)
	execSQL(t, f.st, `INSERT INTO hc_sync_queue (book_id, queued_at, next_at) VALUES (2, ?1, ?1)`, t0)
	before := f.listLines(t, nil)
	wantLines(t, "preview", before, "1/100 Book 1: Up Next, started reading",
		"2/101 Book 2: Up Next, started reading; "+waitPush)

	execSQL(t, f.st, `INSERT INTO hc_lists (id, name, own, books_count, fetched_at) VALUES (30, 'Everything I own', 1, 2000, ?1), (31, 'Up next', 0, 1, ?1)`, t0)
	execSQL(t, f.st, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2000)
		INSERT INTO hc_list_books (list_id, hc_book_id, position) SELECT 30, 5000 + i, i FROM n`)
	execSQL(t, f.st, `INSERT INTO hc_list_books (list_id, hc_book_id, position) VALUES (30, 100, 0), (30, 101, 0), (31, 100, 0)`)
	// Not a number: reading this row would fail the scan.
	execSQL(t, f.st, `INSERT INTO hc_list_books (list_id, hc_book_id, position) VALUES (30, 'not a book', 0)`)

	wantLines(t, "preview with a long unrelated list", f.listLines(t, nil), before...)
	es, err := f.svc.upNextLeavers(context.Background(), SyncSettings{Status: DirBoth}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if e.listID != 10 {
			t.Errorf("list %d (%s) read", e.listID, e.list)
		}
	}
	execSQL(t, f.st, `DELETE FROM hc_sync_queue WHERE book_id = 2`)
	f.drain(t)
	f.sentToLists(t, "sync", "10:100", "10:101")
	if n := count(t, f.st, `SELECT count(*) FROM hc_list_books WHERE list_id IN (30, 31)`); n != 2004 {
		t.Errorf("%d books left on the other lists, want 2004", n)
	}
}

// No own Up next list: nothing is read and nothing leaves.
func TestUpNextWithoutUpNextList(t *testing.T) {
	f := upNextFixture(t)
	execSQL(t, f.st, `UPDATE hc_lists SET own = 0 WHERE id = 10`)
	execSQL(t, f.st, `UPDATE reading_states SET status = 'reading' WHERE book_id = 1`)
	f.onList(t, 10, 100)
	f.onList(t, 11, 100)
	execSQL(t, f.st, `INSERT INTO hc_list_books (list_id, hc_book_id, position) VALUES (11, 'not a book', 0)`)
	es, err := f.svc.upNextLeavers(context.Background(), SyncSettings{Status: DirBoth}, nil)
	if err != nil || len(es) != 0 {
		t.Fatalf("leavers %v, %v; want none", es, err)
	}
}
