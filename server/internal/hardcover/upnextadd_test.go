package hardcover

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"
)

// press presses the Up next button of a book.
func (f *syncFixture) press(t *testing.T, id int64, on bool) UpNextState {
	t.Helper()
	st, err := f.svc.SetUpNext(context.Background(), id, on)
	if err != nil {
		t.Fatalf("up next %v for book %d: %v", on, id, err)
	}
	return st
}

func (f *syncFixture) wantUpNext(t *testing.T, label string, id int64, want UpNextState) {
	t.Helper()
	got, err := f.svc.UpNext(context.Background(), id)
	if err != nil || got != want {
		t.Errorf("%s: %+v, %v; want %+v", label, got, err, want)
	}
}

func (f *syncFixture) wantAdded(t *testing.T, label string, want ...string) {
	t.Helper()
	f.shelf.mu.Lock()
	defer f.shelf.mu.Unlock()
	if !slices.Equal(f.shelf.listAdded, want) {
		t.Errorf("%s: added %q, want %q", label, f.shelf.listAdded, want)
	}
}

func (f *syncFixture) waiting(t *testing.T) int {
	t.Helper()
	return count(t, f.st, `SELECT count(*) FROM hc_up_next_queue`)
}

// retryNow makes what waits after a failure due.
func (f *syncFixture) retryNow(t *testing.T) {
	t.Helper()
	execSQL(t, f.st, `UPDATE hc_up_next_queue SET next_at = ?`, now())
}

// A press puts the book on the own Up next list, at its end, on Hardcover and
// here; pressing again takes it off. Both are in the history.
func TestUpNextByHand(t *testing.T) {
	f := upNextFixture(t)
	ctx := context.Background()
	f.onList(t, 10, 101)
	f.wantUpNext(t, "before", 1, UpNextState{Available: true})
	if st := f.press(t, 1, true); st != (UpNextState{On: true, Available: true}) {
		t.Errorf("right after the press: %+v", st)
	}
	f.svc.sendUpNext(ctx)
	f.expectLists(t, "added", "10:100 10:101")
	f.wantAdded(t, "added", "10:100")
	f.wantUpNext(t, "added", 1, UpNextState{On: true, Available: true})
	if n := count(t, f.st, `SELECT position FROM hc_list_books WHERE list_id = 10 AND hc_book_id = 100`); n != 1 {
		t.Errorf("position %d, want Hardcover's 1", n)
	}
	if n := count(t, f.st, `SELECT books_count FROM hc_lists WHERE id = 10`); n != 2 {
		t.Errorf("the list counts %d books, want 2", n)
	}

	// On already: nothing to send.
	f.press(t, 1, true)
	if n := f.waiting(t); n != 0 {
		t.Errorf("%d waiting after pressing on for a book that is on", n)
	}

	if st := f.press(t, 1, false); st != (UpNextState{Available: true}) {
		t.Errorf("right after taking it off: %+v", st)
	}
	f.svc.sendUpNext(ctx)
	f.expectLists(t, "taken off", "10:101")
	if n := f.waiting(t); n != 0 {
		t.Errorf("%d still waiting", n)
	}
	for q, label := range map[string]string{
		`old_value = '' AND new_value = 'Up Next'`: "added", `old_value = 'Up Next' AND new_value = ''`: "taken off"} {
		if n := count(t, f.st, `SELECT count(*) FROM hc_sync_log WHERE field = 'list' AND book_id = 1 AND outcome = 'done' AND message = 'by hand' AND `+q); n != 1 {
			t.Errorf("%d history entries for %s, want 1", n, label)
		}
	}
}

// A new upload that is not matched yet waits, and goes on the list in the
// first round after it is linked.
func TestUpNextWaitsForTheLink(t *testing.T) {
	f := upNextFixture(t)
	f.linked(t, 5, 105, 200)
	execSQL(t, f.st, `UPDATE books SET hardcover_id = NULL WHERE id = 5`)
	f.press(t, 5, true)
	f.svc.sendUpNext(context.Background())
	f.wantAdded(t, "not linked")
	f.wantUpNext(t, "not linked", 5, UpNextState{On: true, Available: true, Waiting: WaitLink})
	execSQL(t, f.st, `UPDATE books SET hardcover_id = 105 WHERE id = 5`)
	f.svc.syncRound(context.Background(), now(), now())
	f.expectLists(t, "linked", "10:105")
	f.wantUpNext(t, "linked", 5, UpNextState{On: true, Available: true})

	// Taken back before the link: nothing is ever sent.
	f.linked(t, 6, 106, 200)
	execSQL(t, f.st, `UPDATE books SET hardcover_id = NULL WHERE id = 6`)
	f.press(t, 6, true)
	f.press(t, 6, false)
	if n := f.waiting(t); n != 0 {
		t.Errorf("%d waiting after taking it back", n)
	}
}

// When Hardcover does not take it, the press is kept, shown and tried again
// after a while, not at once.
func TestUpNextByHandRetries(t *testing.T) {
	f := upNextFixture(t)
	ctx := context.Background()
	f.shelf.failLists = true
	f.press(t, 1, true)
	f.svc.sendUpNext(ctx)
	f.svc.sendUpNext(ctx)
	f.wantAdded(t, "one try until the wait is over", "10:100")
	f.wantUpNext(t, "refused", 1, UpNextState{On: true, Available: true, Waiting: WaitHardcover})
	f.shelf.failLists = false
	f.retryNow(t)
	f.svc.sendUpNext(ctx)
	f.expectLists(t, "tried again", "10:100")
	f.wantUpNext(t, "tried again", 1, UpNextState{On: true, Available: true})
}

// The answer to the addition got lost and the book is taken off again: the
// cache never had it, but it leaves Hardcover's list all the same.
func TestUpNextOffLooksOnHardcover(t *testing.T) {
	f := upNextFixture(t)
	f.press(t, 1, true)
	f.shelf.mu.Lock()
	f.shelf.lists = map[int64]fakeListBook{7000: {10, 100}}
	f.shelf.mu.Unlock()
	f.press(t, 1, false)
	f.svc.sendUpNext(context.Background())
	f.expectLists(t, "taken off", "")
}

// A book being read is not up next: it cannot be put on, one started while it
// waits is not sent, but one still on the list can be taken off.
func TestUpNextAndReading(t *testing.T) {
	f := upNextFixture(t)
	ctx := context.Background()
	f.press(t, 1, true)
	execSQL(t, f.st, `UPDATE reading_states SET status = 'reading' WHERE book_id IN (1, 2)`)
	f.wantUpNext(t, "started while waiting", 1, UpNextState{})
	f.svc.sendUpNext(ctx)
	f.wantAdded(t, "started while waiting")
	if n := f.waiting(t); n != 0 {
		t.Errorf("%d still waiting", n)
	}
	if _, err := f.svc.SetUpNext(ctx, 1, true); !errors.Is(err, ErrBeingRead) {
		t.Errorf("putting on a book being read: %v", err)
	}
	f.onList(t, 10, 101)
	f.wantUpNext(t, "on the list and being read", 2, UpNextState{On: true, Available: true})
	f.press(t, 2, false)
	f.svc.sendUpNext(ctx)
	f.expectLists(t, "taken off", "")
}

// Only the own list with exactly that name; with several, the first one the
// account shows takes the book, and taking it off covers them all.
func TestUpNextWhichList(t *testing.T) {
	f := upNextFixture(t)
	ctx := context.Background()
	execSQL(t, f.st, `INSERT INTO hc_lists (id, name, own, position, fetched_at) VALUES (9, 'Up next archive', 1, 0, ?1), (8, 'UpNext', 1, 5, ?1)`, t0)
	f.press(t, 1, true)
	f.svc.sendUpNext(ctx)
	f.wantAdded(t, "several lists", "10:100")
	f.onList(t, 8, 100)
	f.press(t, 1, false)
	f.svc.sendUpNext(ctx)
	f.sentToLists(t, "taken off", "10:100", "8:100")

	execSQL(t, f.st, `DELETE FROM hc_lists WHERE id IN (8, 10)`)
	if _, err := f.svc.SetUpNext(ctx, 1, true); !errors.Is(err, ErrNoUpNextList) {
		t.Errorf("without a list: %v", err)
	}
	if n := f.waiting(t); n != 0 {
		t.Errorf("%d waiting without a list", n)
	}
}

// It is the owner's own press: it goes out with the two-way sync off, but
// never against an account whose lists were not fetched yet.
func TestUpNextByHandWithoutTheSync(t *testing.T) {
	f := upNextFixture(t)
	ctx := context.Background()
	st, _ := f.svc.SyncSettings(ctx)
	st.Enabled = false
	if _, err := f.svc.SetSyncSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	f.press(t, 1, true)
	f.svc.updateState(ctx, func(st *syncState) { st.CacheToken = "other account" })
	f.svc.syncRound(ctx, now(), time.Time{})
	f.wantAdded(t, "another account's lists")
	f.svc.updateState(ctx, func(st *syncState) { st.CacheToken = f.svc.Client.TokenFingerprint() })
	f.svc.syncRound(ctx, now(), time.Time{})
	f.expectLists(t, "sync off", "10:100")

	f.svc.Client.SetToken("")
	if _, err := f.svc.SetUpNext(ctx, 1, false); !errors.Is(err, ErrNoToken) {
		t.Errorf("without a token: %v", err)
	}
	if _, err := f.svc.UpNext(ctx, 999); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("unknown book: %v", err)
	}
}

// Pressed again while the first request is out: the later press stays and is
// sent next.
func TestUpNextPressedAgainMeanwhile(t *testing.T) {
	f := upNextFixture(t)
	ctx := context.Background()
	held, release := f.gate.Hold(t, "BookServerInsertListBook")
	f.press(t, 1, true)
	done := make(chan struct{})
	go func() { f.svc.sendUpNext(ctx); close(done) }()
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("nothing was sent")
	}
	f.press(t, 1, false)
	release()
	<-done
	f.wantUpNext(t, "first answer in", 1, UpNextState{Available: true})
	f.svc.sendUpNext(ctx)
	f.expectLists(t, "second press sent", "")
	if n := f.waiting(t); n != 0 {
		t.Errorf("%d still waiting", n)
	}
}

// Two library books of one Hardcover book are one entry on the list: both
// show it, and the newest press counts.
func TestUpNextTwoLibraryBooks(t *testing.T) {
	f := upNextFixture(t)
	f.linked(t, 4, 104, 200)
	execSQL(t, f.st, `UPDATE books SET hardcover_id = 100 WHERE id = 4`)
	f.press(t, 1, true)
	f.wantUpNext(t, "the other one", 4, UpNextState{On: true, Available: true})
	f.press(t, 4, false)
	f.wantUpNext(t, "taken off at the other one", 1, UpNextState{Available: true})
	if n := f.waiting(t); n != 1 {
		t.Errorf("%d waiting, want the newest only", n)
	}
}

// A refresh that asked for the lists before a book went on must not take it
// off here again; the next refresh brings the list up to date.
func TestOldListAnswerKeepsNewBook(t *testing.T) {
	f := upNextFixture(t)
	ctx := context.Background()
	asked := now()
	f.press(t, 1, true)
	f.svc.sendUpNext(ctx)
	old := []List{{ID: 10, Name: "Up Next", Own: true}}
	entries := map[int64][]ListEntry{10: {{BookID: 101}}}
	if err := f.svc.saveLists(ctx, old, entries, false, asked); err != nil {
		t.Fatal(err)
	}
	f.wantUpNext(t, "old answer", 1, UpNextState{On: true, Available: true})
	time.Sleep(time.Millisecond) // asked later than the change
	if err := f.svc.saveLists(ctx, old, entries, false, now()); err != nil {
		t.Fatal(err)
	}
	f.wantUpNext(t, "newer answer", 1, UpNextState{Available: true})
}
