package hardcover

import (
	"context"
	"errors"
	"testing"
	"time"

	"bookserver/internal/review"
	"bookserver/internal/store"
)

// unshelve takes every book off the fake Hardcover shelves (done there, so
// the library only hears of it with the next full refresh).
func (f *syncFixture) unshelve() {
	f.shelf.mu.Lock()
	f.shelf.ubs = map[int64]*fakeUB{}
	f.shelf.mu.Unlock()
}

// onShelf changes a book's entry on Hardcover, as its owner would there.
func (f *syncFixture) onShelf(t *testing.T, hcID int64, fn func(*fakeUB)) {
	t.Helper()
	f.shelf.mu.Lock()
	defer f.shelf.mu.Unlock()
	for _, ub := range f.shelf.ubs {
		if ub.BookID == hcID {
			fn(ub)
			ub.At = time.Now().UTC()
			return
		}
	}
	t.Fatalf("book %d is not on the shelf", hcID)
}

func (f *syncFixture) called(op string) int {
	f.shelf.mu.Lock()
	defer f.shelf.mu.Unlock()
	return f.shelf.calls[op]
}

// Removed there and finished here before the next comparison, default rule
// "newest": the book goes back as on its first comparison, with all its
// values, and the library loses none of them.
func TestRemovedAndChangedHereGoesBackWithAllValues(t *testing.T) {
	for _, rule := range []string{"newest", "library"} {
		t.Run(rule, func(t *testing.T) {
			f := newSyncFixture(t)
			f.rules(t, func(s *SyncSettings) { s.Conflicts = rule })
			f.book(t, 1, 100)
			f.update(t, 1, store.ReadingUpdate{Status: ptr("reading"), Rating: ptr(4.0)})
			f.drain(t)
			f.update(t, 1, store.ReadingUpdate{Status: ptr("read")})
			f.unshelve()
			for range 3 {
				f.refresh(t)
			}
			if ub := f.remote(100); ub == nil || ub.Status != 3 || ub.Rating == nil || *ub.Rating != 4 {
				t.Errorf("on Hardcover: %+v, want read with 4 stars", ub)
			}
			if status, _, rating, _ := f.local(t, 1); status != "read" || rating.Float64 != 4 {
				t.Errorf("library: %s, %v stars; want read, 4", status, rating)
			}
		})
	}
}

// askFixture has the rule "Ask me" and the review queue the app uses.
func askFixture(t *testing.T) (*syncFixture, *review.Queue) {
	t.Helper()
	f := newSyncFixture(t)
	q := &review.Queue{Store: f.st}
	f.svc.Review = q
	q.Register(KindConflict, f.svc.ConflictKind())
	f.rules(t, func(s *SyncSettings) { s.Conflicts = "ask" })
	return f, q
}

// conflict returns the one open conflict and its review item.
func (f *syncFixture) conflict(t *testing.T) (SyncConflict, int64) {
	t.Helper()
	ctx := context.Background()
	cs, err := f.svc.Conflicts(ctx)
	if err != nil || len(cs) != 1 {
		t.Fatalf("open conflicts: %+v %v, want one", cs, err)
	}
	items, err := f.st.RQ.ListReviewItems(ctx, 10)
	if err != nil || len(items) != 1 || items[0].Kind != KindConflict {
		t.Fatalf("review items: %+v %v, want the conflict", items, err)
	}
	return cs[0], items[0].ID
}

func (f *syncFixture) noConflict(t *testing.T) {
	t.Helper()
	items, err := f.st.RQ.ListReviewItems(context.Background(), 10)
	if n := f.openConflicts(t); n != 0 || err != nil || len(items) != 0 {
		t.Errorf("%d conflicts and review items %+v left (%v)", n, items, err)
	}
}

func seenAs(c SyncConflict) []review.SeenValue {
	return []review.SeenValue{{Field: c.Field, Library: c.LibraryValue, Hardcover: c.HardcoverValue}}
}

// removedWhileFinishing: reading with 4 stars on both sides, then finished
// here and taken off the Hardcover shelves before the next comparison.
func removedWhileFinishing(t *testing.T) (*syncFixture, *review.Queue) {
	t.Helper()
	f, q := askFixture(t)
	f.book(t, 1, 100)
	f.update(t, 1, store.ReadingUpdate{Status: ptr("reading"), Rating: ptr(4.0)})
	f.drain(t)
	if ub := f.remote(100); ub == nil || ub.Status != 2 {
		t.Fatalf("setup: %+v", ub)
	}
	f.update(t, 1, store.ReadingUpdate{Status: ptr("read")})
	f.unshelve()
	f.refresh(t)
	if c, _ := f.conflict(t); c.Field != "status" || c.LibraryValue != "read" || c.HardcoverValue != "" {
		t.Fatalf("conflict: %+v, want status read against none", c)
	}
	return f, q
}

// "Keep library" for a book taken off Hardcover puts it back there, once and
// with all its values (BS-01).
func TestKeepLibraryAfterRemovalRestoresTheBook(t *testing.T) {
	f, q := removedWhileFinishing(t)
	c, item := f.conflict(t)
	adds := f.called("BookServerInsertUserBook")
	if _, err := q.Decide(context.Background(), item, review.Decision{Action: "keepLibrary", Seen: seenAs(c)}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.drain(t)
		f.refresh(t)
	}
	if ub := f.remote(100); ub == nil || ub.Status != 3 || ub.Rating == nil || *ub.Rating != 4 {
		t.Errorf("on Hardcover: %+v, want read with 4 stars", ub)
	}
	if n := f.called("BookServerInsertUserBook") - adds; n != 1 {
		t.Errorf("added %d times, want once", n)
	}
	if status, _, rating, _ := f.local(t, 1); status != "read" || rating.Float64 != 4 {
		t.Errorf("library: %s, %v stars; want read, 4", status, rating.Float64)
	}
	f.noConflict(t)

	// The decision was for that one removal: taken off again, it stays off.
	f.unshelve()
	for range 2 {
		f.refresh(t)
		f.drain(t)
	}
	if ub := f.remote(100); ub != nil {
		t.Errorf("a later removal was undone: %+v", ub)
	}
}

// "Keep Hardcover" agrees to the removal: nothing is sent, the library keeps
// its values.
func TestKeepHardcoverAfterRemovalLeavesItOff(t *testing.T) {
	f, q := removedWhileFinishing(t)
	c, item := f.conflict(t)
	before := f.mutations()
	if _, err := q.Decide(context.Background(), item, review.Decision{Action: "keepHardcover", Seen: seenAs(c)}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.drain(t)
		f.refresh(t)
	}
	if ub := f.remote(100); ub != nil || f.mutations() != before {
		t.Errorf("on Hardcover: %+v after %d writes, want nothing", ub, f.mutations()-before)
	}
	if status, _, rating, _ := f.local(t, 1); status != "read" || rating.Float64 != 4 {
		t.Errorf("library: %s, %v stars; want read, 4 (kept)", status, rating.Float64)
	}
	f.noConflict(t)
}

// A restore that fails is tried again later, by the queue or the next full
// refresh, until the book is back.
func TestFailedRestoreIsTriedAgain(t *testing.T) {
	for _, by := range []string{"queue", "refresh"} {
		t.Run(by, func(t *testing.T) {
			f, q := removedWhileFinishing(t)
			_, item := f.conflict(t)
			if _, err := q.Resolve(context.Background(), item, "keepLibrary", nil); err != nil {
				t.Fatal(err)
			}
			// Hardcover fails when it is asked about the book, before the add.
			f.gate.Replace(func(op string, _ map[string]any) (string, bool) {
				return `{"errors":[{"message":"test: try later"}]}`, op == "BookServerUserBookByBook"
			})
			f.drain(t)
			if ub := f.remote(100); ub != nil {
				t.Fatalf("added although Hardcover failed: %+v", ub)
			}
			if attempts, _, _, ok := f.queueRow(t, 1); !ok || attempts != 1 {
				t.Fatalf("queue: attempts %d, there %v; want 1 failed attempt", attempts, ok)
			}
			f.gate.Replace(nil)
			if by == "queue" {
				execSQL(t, f.st, `UPDATE hc_sync_queue SET next_at = queued_at`) // the wait is over
				f.drain(t)
			} else {
				f.refresh(t)
			}
			if ub := f.remote(100); ub == nil || ub.Status != 3 {
				t.Errorf("on Hardcover: %+v, want read", ub)
			}
			f.noConflict(t)
		})
	}
}

// ratingConflict: 2 stars agreed, then 3 here and 4 on Hardcover.
func ratingConflict(t *testing.T) (*syncFixture, *review.Queue) {
	t.Helper()
	f, q := askFixture(t)
	f.book(t, 1, 100)
	f.update(t, 1, store.ReadingUpdate{Rating: ptr(2.0)})
	f.drain(t)
	f.update(t, 1, store.ReadingUpdate{Rating: ptr(3.0)})
	f.onShelf(t, 100, func(ub *fakeUB) { ub.Rating = ptr(4.0) })
	f.refresh(t)
	return f, q
}

func wantRatings(t *testing.T, c SyncConflict, library, hardcover string) {
	t.Helper()
	if c.Field != "rating" || c.LibraryValue != library || c.HardcoverValue != hardcover {
		t.Fatalf("conflict: %+v, want rating %s here and %s on Hardcover", c, library, hardcover)
	}
}

// An open conflict shows the current values of both sides, the ones a
// decision applies (BS-09). It stays the same conflict.
func TestOpenConflictFollowsTheValues(t *testing.T) {
	f, q := ratingConflict(t)
	first, item := f.conflict(t)
	wantRatings(t, first, "3", "4")

	f.onShelf(t, 100, func(ub *fakeUB) { ub.Rating = ptr(5.0) })
	f.refresh(t)
	c, again := f.conflict(t)
	wantRatings(t, c, "3", "5")
	if again != item || !c.DetectedAt.Equal(first.DetectedAt) {
		t.Errorf("a new conflict (item %d, %v) instead of the open one (%d, %v)", again, c.DetectedAt, item, first.DetectedAt)
	}
	f.update(t, 1, store.ReadingUpdate{Rating: ptr(1.0)})
	f.drain(t)
	c, _ = f.conflict(t)
	wantRatings(t, c, "1", "5")

	before := f.mutations()
	if _, err := q.Decide(context.Background(), item, review.Decision{Action: "keepHardcover", Seen: seenAs(c)}); err != nil {
		t.Fatal(err)
	}
	f.drain(t)
	if _, _, rating, _ := f.local(t, 1); rating.Float64 != 5 || f.mutations() != before {
		t.Errorf("library: %v stars after %d writes to Hardcover; want 5, none", rating.Float64, f.mutations()-before)
	}
	f.noConflict(t)
}

// A decision from a view with old values is refused and changes nothing on
// either side; the conflict stays, with the current values (BS-09).
func TestStaleDecisionIsRefused(t *testing.T) {
	ctx := context.Background()
	for _, action := range []string{"keepLibrary", "keepHardcover"} {
		t.Run(action, func(t *testing.T) {
			f, q := ratingConflict(t)
			old, item := f.conflict(t)
			f.onShelf(t, 100, func(ub *fakeUB) { ub.Rating = ptr(5.0) })
			f.refresh(t)
			before := f.mutations()
			for what, seen := range map[string][]review.SeenValue{"old values": seenAs(old), "no values": {}} {
				if _, err := q.Decide(ctx, item, review.Decision{Action: action, Seen: seen}); !errors.Is(err, review.ErrStale) {
					t.Fatalf("%s: %v, want ErrStale", what, err)
				}
			}
			f.drain(t)
			f.refresh(t)
			if n := f.mutations() - before; n != 0 {
				t.Errorf("%d writes to Hardcover", n)
			}
			if _, _, rating, _ := f.local(t, 1); rating.Float64 != 3 {
				t.Errorf("library: %v stars, want 3 (unchanged)", rating.Float64)
			}
			c, same := f.conflict(t)
			wantRatings(t, c, "3", "5")
			if same != item {
				t.Errorf("review item %d, want %d", same, item)
			}

			// Decided again on what is there now.
			if _, err := q.Decide(ctx, item, review.Decision{Action: action, Seen: seenAs(c)}); err != nil {
				t.Fatal(err)
			}
			f.drain(t)
			want := map[string]float64{"keepLibrary": 3, "keepHardcover": 5}[action]
			if _, _, rating, _ := f.local(t, 1); rating.Float64 != want || *f.remote(100).Rating != want {
				t.Errorf("library %v, Hardcover %v stars; want %v on both", rating.Float64, *f.remote(100).Rating, want)
			}
			f.noConflict(t)
		})
	}
}

// Changed here with no comparison since (manual pushes): the refusal itself
// brings the conflict up to date, or ends it when both sides agree by now.
func TestStaleDecisionBringsTheConflictUpToDate(t *testing.T) {
	ctx := context.Background()
	f, q := ratingConflict(t)
	f.rules(t, func(s *SyncSettings) { s.Push = "manual" })
	old, item := f.conflict(t)
	f.update(t, 1, store.ReadingUpdate{Rating: ptr(1.0)})
	if _, err := q.Decide(ctx, item, review.Decision{Action: "keepLibrary", Seen: seenAs(old)}); !errors.Is(err, review.ErrStale) {
		t.Fatalf("decision on 3 stars with 1 star here now: %v, want ErrStale", err)
	}
	now1, _ := f.conflict(t)
	wantRatings(t, now1, "1", "4")

	f.update(t, 1, store.ReadingUpdate{Rating: ptr(4.0)})
	if _, err := q.Decide(ctx, item, review.Decision{Action: "keepLibrary", Seen: seenAs(now1)}); !errors.Is(err, review.ErrStale) {
		t.Fatalf("decision on a settled conflict: %v, want ErrStale", err)
	}
	f.noConflict(t)
}

// A refresh, quick or full, never sends edits before their time: they wait
// for the next batch, or for "Sync now" in manual mode. What changed on
// Hardcover comes in all the same (BS-11).
func TestRefreshLeavesEditsToTheBatch(t *testing.T) {
	ctx := context.Background()
	quick := func(t *testing.T, f *syncFixture) {
		t.Helper()
		res, err := f.svc.refresh(ctx, false, func(float64, string) {})
		if err != nil || res.Full {
			t.Fatalf("quick refresh: %+v %v", res, err)
		}
	}
	for _, c := range []struct {
		push string
		send func(t *testing.T, f *syncFixture, batch time.Time) // the moment they may go
	}{
		{"batched", func(t *testing.T, f *syncFixture, batch time.Time) {
			if got := f.svc.syncRound(ctx, batch.Add(12*time.Hour), batch); !got.Equal(batch.Add(12 * time.Hour)) {
				t.Errorf("last batch now %v, want the one just sent", got)
			}
		}},
		{"batched, Sync now", func(t *testing.T, f *syncFixture, _ time.Time) { f.syncNowJob(t) }},
		{"manual", func(t *testing.T, f *syncFixture, batch time.Time) {
			before := f.mutations()
			f.svc.syncRound(ctx, batch.Add(1000*time.Hour), batch)
			if n := f.mutations() - before; n != 0 {
				t.Fatalf("manual mode sent %d writes on its own", n)
			}
			f.syncNowJob(t)
		}},
	} {
		t.Run(c.push, func(t *testing.T) {
			f := newSyncFixture(t)
			mode := c.push
			if mode != "manual" {
				mode = "batched"
			}
			f.rules(t, func(s *SyncSettings) { s.Push, s.BatchMinutes = mode, 720 })
			f.book(t, 1, 100)
			f.book(t, 2, 200)
			f.refresh(t) // a new token's account is fetched in full before Sync now may push (BS-20)
			f.syncNowJob(t)
			f.refresh(t)
			batch := now() // the last batch went out
			if f.remote(100) == nil || f.remote(200) == nil {
				t.Fatal("setup: the books are not on Hardcover")
			}
			before := f.mutations()

			f.update(t, 1, store.ReadingUpdate{Rating: ptr(4.0)})
			f.onShelf(t, 200, func(ub *fakeUB) { ub.Rating = ptr(2.0) })
			quick(t, f)
			if _, _, rating, _ := f.local(t, 2); rating.Float64 != 2 {
				t.Errorf("book 2: %v stars after the quick refresh, want Hardcover's 2", rating.Float64)
			}
			f.onShelf(t, 200, func(ub *fakeUB) { ub.Rating = ptr(3.0) })
			f.refresh(t)
			if _, _, rating, _ := f.local(t, 2); rating.Float64 != 3 {
				t.Errorf("book 2: %v stars after the full refresh, want Hardcover's 3", rating.Float64)
			}
			if got := f.svc.syncRound(ctx, batch.Add(12*time.Hour-time.Second), batch); !got.Equal(batch) {
				t.Errorf("a batch went out at %v, before it was due", got)
			}
			if n := f.mutations() - before; n != 0 || f.remote(100).Rating != nil {
				t.Fatalf("%d writes to Hardcover before the batch (rating %v)", n, f.remote(100).Rating)
			}
			if attempts, _, _, ok := f.queueRow(t, 1); !ok || attempts != 0 {
				t.Fatalf("the edit is not waiting in the queue (there %v, attempts %d)", ok, attempts)
			}

			c.send(t, f, batch)
			if ub := f.remote(100); ub.Rating == nil || *ub.Rating != 4 {
				t.Fatalf("after its time: rating %v on Hardcover, want 4", ub.Rating)
			}
			if n := f.mutations() - before; n != 1 {
				t.Errorf("%d writes for one edit", n)
			}
			f.refresh(t)
			f.svc.syncRound(ctx, batch.Add(48*time.Hour), batch)
			if n := f.mutations() - before; n != 1 {
				t.Errorf("sent again: %d writes", n)
			}
			if _, _, _, ok := f.queueRow(t, 1); ok {
				t.Error("the edit is still in the queue")
			}
		})
	}
}

// With pushes "right away" a refresh sends what it finds, as before.
func TestRefreshPushesInInstantMode(t *testing.T) {
	f := newSyncFixture(t)
	f.book(t, 1, 100)
	f.drain(t)
	f.update(t, 1, store.ReadingUpdate{Rating: ptr(4.0)})
	f.refresh(t)
	if ub := f.remote(100); ub == nil || ub.Rating == nil || *ub.Rating != 4 {
		t.Errorf("on Hardcover: %+v, want 4 stars", ub)
	}
}

// syncNowJob runs "Sync now" as the app does, as a job, and waits for it.
func (f *syncFixture) syncNowJob(t *testing.T) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	j, err := f.svc.EnqueueSync(ctx)
	if err != nil {
		stop()
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { f.svc.Jobs.Run(ctx); close(ended) }()
	defer func() { stop(); <-ended }()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var status, message string
		if err := f.st.R.QueryRow(`SELECT status, message FROM jobs WHERE id = ?`, j.ID).Scan(&status, &message); err != nil {
			t.Fatal(err)
		}
		if status == "done" {
			return
		}
		if (status != "queued" && status != "running") || time.Now().After(deadline) {
			t.Fatalf("Sync now: %s %s", status, message)
		}
	}
}
