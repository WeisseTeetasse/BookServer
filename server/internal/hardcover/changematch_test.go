package hardcover

import (
	"context"
	"slices"
	"testing"
	"time"
)

func (f *syncFixture) change(t *testing.T, id, hcID int64, removeOld bool) ChangeMatchResult {
	t.Helper()
	res, err := f.svc.ChangeMatch(context.Background(), id, hcID, removeOld)
	if err != nil {
		t.Fatalf("change match of book %d to %d: %v", id, hcID, err)
	}
	if res.Match.HCBookID == nil || *res.Match.HCBookID != hcID || res.Match.State != "confirmed" {
		t.Fatalf("match after the change: %+v", res.Match)
	}
	return res
}

func (f *syncFixture) hcBook(t *testing.T, hcID int64) {
	t.Helper()
	execSQL(t, f.st, `INSERT INTO hc_books (id, title, pages, fetched_at) VALUES (?, ?, 200, ?) ON CONFLICT (id) DO NOTHING`,
		hcID, "Right book", time.Now().UTC())
}

// What the sync took over from the wrong book goes back to what it was
// before; the right book then gets the library's own values, and the wrong
// book's entry stays on the shelves unless asked.
func TestChangeMatchTakesBackTheWrongBooksValues(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.setLocal(t, 1, libState{status: "want"}, t0)
	f.shelve(t, 100, hcEntry{status: 5, rating: ptr(2.0), at: t0.Add(time.Hour)}) // DNF'd on Hardcover: another book
	f.drain(t)
	if st, _, r, _ := f.local(t, 1); st != "dnf" || !r.Valid || r.Float64 != 2 {
		t.Fatalf("before: status %q rating %v, want dnf from the wrong book", st, r)
	}

	f.hcBook(t, 200)
	res := f.change(t, 1, 200, false)
	slices.Sort(res.Restored)
	if !slices.Equal(res.Restored, []string{"rating", "status"}) || res.Removing {
		t.Errorf("restored %v removing %v, want status and rating, nothing removed", res.Restored, res.Removing)
	}
	if st, _, r, _ := f.local(t, 1); st != "want" || r.Valid {
		t.Errorf("after: status %q rating %v, want back to want with no rating", st, r)
	}
	if n := count(t, f.st, `SELECT count(*) FROM hc_sync_log WHERE book_id = 1 AND direction = 'none' AND hc_book_id = 100 AND outcome = 'done'`); n != 2 {
		t.Errorf("%d history lines for what was taken back, want 2", n)
	}

	f.drain(t)
	if ub := f.remote(200); ub == nil || ub.Status != 1 || ub.Rating != nil {
		t.Errorf("right book on Hardcover: %+v, want Want to read without a rating", ub)
	}
	if ub := f.remote(100); ub == nil || ub.Status != 5 {
		t.Errorf("the wrong book's entry: %+v, want left as it was", ub)
	}
	if st, _, _, _ := f.local(t, 1); st != "want" {
		t.Errorf("status %q after the first comparison with the right book", st)
	}
}

// Values the library changed itself stay and go to the right book; only a
// value whose newest change was a pull from the wrong book goes back.
func TestChangeMatchKeepsTheLibrarysOwnValues(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.setLocal(t, 1, libState{status: "want"}, t0)
	f.shelve(t, 100, hcEntry{status: 3, rating: ptr(3.0), started: "2026-11-01", finished: "2026-11-20", at: t0.Add(time.Hour)})
	f.drain(t)
	if st, _, _, _ := f.local(t, 1); st != "read" {
		t.Fatalf("before: status %q, want read from the wrong book", st)
	}
	// Rated again here; that goes out to the wrong book.
	f.setLocal(t, 1, libState{status: "read", progress: ptr(1.0), rating: ptr(4.5), started: noon(1), finished: noon(20)}, time.Now())
	execSQL(t, f.st, `UPDATE reading_states SET started_at = (SELECT started_at FROM reading_states WHERE book_id = 1) WHERE book_id = 1`)
	f.drain(t)
	if ub := f.remote(100); ub == nil || ub.Rating == nil || *ub.Rating != 4.5 {
		t.Fatalf("the new rating did not go out: %+v", ub)
	}

	f.hcBook(t, 200)
	res := f.change(t, 1, 200, false)
	if slices.Contains(res.Restored, "rating") || !slices.Contains(res.Restored, "status") {
		t.Errorf("restored %v, want the status but not the library's own rating", res.Restored)
	}
	if st, _, r, _ := f.local(t, 1); st != "want" || !r.Valid || r.Float64 != 4.5 {
		t.Errorf("after: status %q rating %v, want want with the own rating 4.5", st, r)
	}
}

// A book linked for the first time, or linked again to the same book, is a
// plain SetMatch: nothing is taken back.
func TestChangeMatchOfAnUnlinkedBook(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	execSQL(t, f.st, `UPDATE books SET hardcover_id = NULL WHERE id = 1`)
	res := f.change(t, 1, 100, true)
	if len(res.Restored) > 0 || res.Removing {
		t.Errorf("first link: %+v", res)
	}
	if n := count(t, f.st, `SELECT count(*) FROM hc_removals`); n != 0 {
		t.Errorf("%d removals queued for a first link", n)
	}
}

// Asked to, the wrong book leaves the Hardcover shelves and the Up next
// list, and the right one takes its place on Up next. A wrong book that
// another library book is linked to stays.
func TestChangeMatchRemovesTheOldBookAndMovesUpNext(t *testing.T) {
	f := upNextFixture(t)
	ctx := context.Background()
	f.onList(t, 10, 100) // the listed books are 100-109 (listed)
	f.hcBook(t, 105)

	l, err := f.svc.Match(ctx, 1)
	if err != nil {
		// Book 1 has no hc_matches row in the fixture; give it one.
		execSQL(t, f.st, `INSERT INTO hc_matches (book_id, state, hc_book_id, score, method, candidates, updated_at) VALUES (1, 'auto', 100, 1, 'isbn', '[]', ?)`, t0)
		if l, err = f.svc.Match(ctx, 1); err != nil {
			t.Fatal(err)
		}
	}
	if l.Linked == nil || l.Linked.Book.ID != 100 || l.Linked.Status != "want" || !l.Linked.UpNext {
		t.Errorf("linked before: %+v", l.Linked)
	}

	res := f.change(t, 1, 105, true)
	if !res.Removing {
		t.Errorf("the old book is not being removed: %+v", res)
	}
	if res.Match.Linked == nil || res.Match.Linked.Book.ID != 105 {
		t.Errorf("linked after: %+v", res.Match.Linked)
	}
	f.drain(t)
	f.svc.sendUpNext(ctx)
	if ub := f.remote(100); ub != nil {
		t.Errorf("the old book is still on the shelves: %+v", ub)
	}
	if ub := f.remote(105); ub == nil || ub.Status != 1 {
		t.Errorf("the right book on the shelves: %+v, want Want to read", ub)
	}
	f.expectLists(t, "Up next moved", "10:105")

	// Book 2's Hardcover book is also book 4's: it stays.
	f.linked(t, 4, 101, 200)
	f.hcBook(t, 106)
	if res := f.change(t, 2, 106, true); res.Removing {
		t.Errorf("a Hardcover book another library book has is being removed")
	}
	f.drain(t)
	if ub := f.remote(101); ub == nil {
		t.Errorf("the shared Hardcover book left the shelves")
	}
}

// Removing a deleted book's shelf entry takes it off Up next too: Hardcover
// keeps the list entry of a deleted shelf entry.
func TestRemovalLeavesUpNext(t *testing.T) {
	f := upNextFixture(t)
	f.onList(t, 10, 102)
	execSQL(t, f.st, `UPDATE books SET hardcover_id = NULL WHERE id = 3`)
	execSQL(t, f.st, `INSERT INTO hc_removals (hc_book_id, user_book_id, title, queued_at, next_at) VALUES (102, NULL, 'Book 3', ?1, ?1)`, t0)
	f.drain(t)
	if ub := f.remote(102); ub != nil {
		t.Errorf("still on the shelves: %+v", ub)
	}
	f.expectLists(t, "after the removal", "")
}

func TestHardcoverSlug(t *testing.T) {
	for in, want := range map[string]string{
		"https://hardcover.app/books/echoes-1998":        "echoes-1998",
		"hardcover.app/books/echoes-1998/editions":       "echoes-1998",
		"  http://www.hardcover.app/books/dune?ref=x ":   "dune",
		"https://hardcover.app/books/the-hobbit#reviews": "the-hobbit",
		"echoes": "",
		"https://hardcover.app/authors/dean-wesley-smith":     "",
		"https://example.com/hardcover.app/books/echoes-1998": "",
	} {
		if got := hardcoverSlug(in); got != want {
			t.Errorf("hardcoverSlug(%q) = %q, want %q", in, got, want)
		}
	}
}
