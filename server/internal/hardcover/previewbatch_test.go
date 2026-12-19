package hardcover

import (
	"context"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// PERF-01 part 2: the preview reads every book in a fixed number of queries.
// These tests hold the batched reads to the one-book reads the sync uses.

// batchFixture is a library with one linked book in each interesting state.
func batchFixture(t *testing.T) *syncFixture {
	t.Helper()
	f := newSyncFixture(t)
	// 1: read, rated, a review waiting.
	f.finished(t, 1, 100)
	f.save(t, 1, ReviewInput{Rating: 4})
	f.drain(t)
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Waiting review."})
	// 2: reading here and on Hardcover with 40 %: a progress seed is due.
	f.linked(t, 2, 200, 200)
	f.setLocal(t, 2, libState{status: "reading"}, t0)
	f.agreed(t, 2, 200, kv{"status": "reading", "progress": "", "rating": "", "started": "", "finished": ""})
	f.shelve(t, 200, hcEntry{status: 2, pages: ptr(80), at: t0})
	// 3: linked, not on the shelves.
	f.linked(t, 3, 300, 0)
	// 4: an open conflict and fields changed at known times.
	f.linked(t, 4, 400, 300)
	f.setLocal(t, 4, libState{status: "read", progress: ptr(1.0), rating: ptr(3.5), finished: noon(12)}, t0)
	f.changedAt(t, 4, "rating", t0.Add(time.Hour))
	f.changedAt(t, 4, "status", t0.Add(2*time.Hour))
	f.shelve(t, 400, hcEntry{status: 3, rating: ptr(4.5), finished: "2026-12-11", at: t0.Add(3 * time.Hour)})
	execSQL(t, f.st, `INSERT INTO hc_sync_conflicts (book_id, field, library_value, hardcover_value, detected_at)
		VALUES (4, 'rating', '3.5', '4.5', ?)`, t0)
	// 5: Hardcover says "reading" (paused) while the library wants it:
	// pulling "reading" makes the seed after the pull due.
	f.linked(t, 5, 500, 100)
	f.agreed(t, 5, 500, kv{"status": "want", "progress": "", "rating": "", "started": "", "finished": ""})
	f.shelve(t, 500, hcEntry{status: 4, pages: ptr(25), at: t0.Add(time.Hour)})
	// 6: not linked at all.
	execSQL(t, f.st, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (6, 'u6', 'Loose', 'Loose', ?, ?)`, t0, t0)
	return f
}

func TestLoadRowsSameAsOneByOne(t *testing.T) {
	f := batchFixture(t)
	ctx := context.Background()
	rows, err := f.svc.loadRows(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, r := range rows {
		ids = append(ids, r.BookID)
		one, ok, err := f.svc.loadRow(ctx, r.BookID)
		if err != nil || !ok {
			t.Fatalf("book %d alone: ok %v, %v", r.BookID, ok, err)
		}
		if !reflect.DeepEqual(one, r) {
			t.Errorf("book %d:\n batch %+v\n alone %+v", r.BookID, r, one)
		}
	}
	// Linked books only, by title ("Book 1".."Book 5"; book 1 has its own).
	want := []int64{}
	q, err := f.st.R.Query(`SELECT id FROM books WHERE hardcover_id IS NOT NULL ORDER BY sort_title, id`)
	if err != nil {
		t.Fatal(err)
	}
	for q.Next() {
		var id int64
		if err := q.Scan(&id); err != nil {
			t.Fatal(err)
		}
		want = append(want, id)
	}
	q.Close()
	if !slices.Equal(ids, want) || len(ids) != 5 {
		t.Errorf("books %v, want %v", ids, want)
	}
	// The fixture covers what it claims to.
	byID := map[int64]syncRow{}
	for _, r := range rows {
		byID[r.BookID] = r
	}
	if c := byID[4].Conflicts["rating"]; c.Library != "3.5" || c.Hardcover != "4.5" {
		t.Errorf("book 4 conflict: %+v", byID[4].Conflicts)
	}
	if !byID[4].ChangedAt["status"].Equal(t0.Add(2 * time.Hour)) {
		t.Errorf("book 4 change times: %v", byID[4].ChangedAt)
	}
	if byID[3].HasRemote || !byID[2].HasRemote {
		t.Errorf("shelves: book 3 %v, book 2 %v", byID[3].HasRemote, byID[2].HasRemote)
	}
	if _, ok, _ := f.svc.loadRow(ctx, 6); ok {
		t.Error("an unlinked book has a sync row")
	}
	if _, ok, _ := f.svc.loadRow(ctx, 0); ok {
		t.Error("book 0 has a sync row")
	}
}

// The preview's batched seeds and reviews are the ones the sync would read
// for each book.
func TestPreviewBatchSameAsOneByOne(t *testing.T) {
	f := batchFixture(t)
	ctx := context.Background()
	st, err := f.svc.SyncSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	all, err := f.svc.SyncPreview(ctx, &st)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := f.svc.loadRows(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var want []SyncChange
	seen := map[string]bool{}
	for _, r := range rows {
		pv := previewInputs{reviews: map[int64]waitingReview{}}
		if pv.seedNow, err = f.svc.seedsDue(ctx, r.BookID, st, false); err != nil {
			t.Fatal(err)
		}
		if pv.seedAfterPull, err = f.svc.seedsDue(ctx, r.BookID, st, true); err != nil {
			t.Fatal(err)
		}
		if w, ok, err := f.svc.reviewWaiting(ctx, r.BookID, st); err != nil {
			t.Fatal(err)
		} else if ok {
			pv.reviews[r.BookID] = w
		}
		cs := previewBook(r, st, pv)
		for _, c := range cs {
			seen[fmt.Sprintf("%d %s %s", c.BookID, c.Field, c.Message)] = true
		}
		want = append(want, cs...)
	}
	if !reflect.DeepEqual(all, want) {
		t.Errorf("batched preview:\n got  %+v\n want %+v", all, want)
	}
	for _, line := range []string{
		"1 review your review waits to be sent",
		"2 progress taken over once, as a start for the Kobo",
		"5 progress taken over once, as a start for the Kobo",
	} {
		if !seen[line] {
			t.Errorf("the fixture no longer shows %q: %v", line, seen)
		}
	}
}

// A twin is searched once per state of the cached shelves: a change to them
// is seen by the next preview.
func TestTwinFollowsShelfChanges(t *testing.T) {
	f := twinFixture(t)
	ctx := context.Background()
	twin := func() int64 {
		t.Helper()
		r, ok, err := f.svc.loadRow(ctx, 1)
		if err != nil || !ok {
			t.Fatalf("row: %v %v", ok, err)
		}
		return r.Twin
	}
	if got := twin(); got != 500 {
		t.Fatalf("twin %d, want 500", got)
	}
	g1, err := f.svc.shelfGen(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := twin(); got != 500 {
		t.Fatalf("twin again %d, want 500", got)
	}
	if g2, _ := f.svc.shelfGen(ctx); g2 != g1 {
		t.Error("an unchanged shelf started a new generation")
	}
	// Taken off the shelves (as a refresh would leave the cache).
	execSQL(t, f.st, `DELETE FROM hc_user_books WHERE hc_book_id = 500`)
	if got := twin(); got != 0 {
		t.Errorf("twin after it left the shelves: %d, want 0", got)
	}
	ds, err := f.svc.Duplicates(ctx)
	if err != nil || len(ds) != 0 {
		t.Errorf("duplicates after it left the shelves: %+v %v", ds, err)
	}
	// Back on them.
	f.refresh(t)
	if got := twin(); got != 500 {
		t.Errorf("twin after it came back: %d, want 500", got)
	}
	// The twin's record renamed on Hardcover: no longer the same book.
	execSQL(t, f.st, `UPDATE hc_books SET title = 'A Different Book', fetched_at = ? WHERE id = 500`, time.Now().UTC().Add(time.Minute))
	if got := twin(); got != 0 {
		t.Errorf("twin after a rename: %d, want 0", got)
	}
}

// The bag distance never says a pair cannot reach the threshold when it can:
// bagRatio is never below levRatio.
func TestBagRatioBoundsLevRatio(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))
	alphabet := []rune("abcde fgé日本")
	word := func(n int) string {
		r := make([]rune, n)
		for i := range r {
			r[i] = alphabet[rng.IntN(len(alphabet))]
		}
		return string(r)
	}
	for i := range 20000 {
		n := rng.IntN(20)
		if i%500 == 0 {
			n = 290 + rng.IntN(30) // around levRatio's cap
		}
		a := word(n)
		b := []rune(a)
		for range rng.IntN(4) { // a few edits, so pairs near the threshold occur
			if len(b) == 0 {
				break
			}
			b[rng.IntN(len(b))] = alphabet[rng.IntN(len(alphabet))]
		}
		bs := string(b)
		if rng.IntN(3) == 0 {
			bs = word(rng.IntN(20))
		}
		if lr, br := levRatio(a, bs), bagRatio(runeBag(a), runeBag(bs)); br < lr-1e-12 {
			t.Fatalf("%q vs %q: bag %.4f below lev %.4f", a, bs, br, lr)
		}
		sa, sb := strings.Fields(a), strings.Fields(bs)
		slices.Sort(sa)
		slices.Sort(sb)
		ja, jb := strings.Join(sa, " "), strings.Join(sb, " ")
		if lr, br := levRatio(ja, jb), bagRatio(runeBag(ja), runeBag(jb)); br < lr-1e-12 {
			t.Fatalf("sorted %q vs %q: bag %.4f below lev %.4f", ja, jb, br, lr)
		}
	}
}
