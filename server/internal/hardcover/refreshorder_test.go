package hardcover

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"bookserver/internal/store"
)

// BS-07: a refresh asks Hardcover for the shelves, then saves the answer. A
// push that lands in between is newer than that answer and must not be
// undone by it, while an edit made on Hardcover after the push still comes in.

// heldRefresh starts a refresh and returns once Hardcover has worked out its
// shelf answer, which is held on the way back. finish lets it go and waits
// for the refresh to end.
func (f *syncFixture) heldRefresh(t *testing.T, full bool) (finish func()) {
	t.Helper()
	op := "BookServerUserBooksSince"
	if full {
		op = "BookServerUserBooks"
	}
	held, release := f.gate.Hold(t, op)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel) // runs before the hold's own cleanup releases it
	done := make(chan error, 1)
	go func() {
		_, err := f.svc.refresh(ctx, full, func(float64, string) {})
		done <- err
	}()
	select {
	case <-held:
	case err := <-done:
		t.Fatalf("the refresh ended before Hardcover answered: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the refresh never asked Hardcover for the shelves")
	}
	return func() {
		t.Helper()
		release()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("refresh: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the refresh did not end after its answer was let go")
		}
	}
}

type cachedEntry struct {
	status string
	rating sql.NullFloat64
}

func (f *syncFixture) cached(t *testing.T, hcID int64) cachedEntry {
	t.Helper()
	var c cachedEntry
	if err := f.st.R.QueryRow(`SELECT status, rating FROM hc_user_books WHERE hc_book_id = ?`, hcID).Scan(&c.status, &c.rating); err != nil {
		t.Fatalf("cached entry %d: %v", hcID, err)
	}
	return c
}

func (f *syncFixture) update(t *testing.T, id int64, u store.ReadingUpdate) {
	t.Helper()
	if err := f.st.UpdateReadingState(context.Background(), id, u, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
}

func (f *syncFixture) openConflicts(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.st.R.QueryRow(`SELECT count(*) FROM hc_sync_conflicts`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Finished on the Kobo while a refresh waits for Hardcover's answer: the
// push goes out, and the answer that still says "reading" changes nothing,
// in the library, the cache or the agreed status. Nothing goes back to
// Hardcover, then or on the next refresh.
func TestOldRefreshAnswerKeepsPushedStatus(t *testing.T) {
	for _, full := range []bool{true, false} {
		name := "quick refresh"
		if full {
			name = "full refresh"
		}
		t.Run(name, func(t *testing.T) {
			f := newSyncFixture(t)
			f.book(t, 1, 100)
			f.update(t, 1, store.ReadingUpdate{Status: ptr("reading")})
			f.drain(t)
			f.refresh(t) // both sides agree on reading; a quick refresh needs an earlier one
			if ub := f.remote(100); ub == nil || ub.Status != 2 {
				t.Fatalf("setup: %+v", ub)
			}

			finish := f.heldRefresh(t, full) // Hardcover answered "reading"
			f.update(t, 1, store.ReadingUpdate{Status: ptr("read")})
			f.drain(t)
			if ub := f.remote(100); ub.Status != 3 {
				t.Fatalf("push: Hardcover status %d", ub.Status)
			}
			sent := f.mutations()
			finish()

			check := func(when string) {
				t.Helper()
				l := f.lib(t, 1)
				if l.status != "read" || !l.progress.Valid || l.progress.Float64 != 1 || !l.finished.Valid {
					t.Errorf("%s: library %s, progress %v, finished %v; want read, 100 %%, a finish date", when, l.status, l.progress, l.finished)
				}
				if c := f.cached(t, 100); c.status != "read" {
					t.Errorf("%s: cached Hardcover status %q, want read", when, c.status)
				}
				if b, _ := f.baseOf(t, 1, "status"); b != "read" {
					t.Errorf("%s: agreed status %q, want read", when, b)
				}
				if ub := f.remote(100); ub.Status != 3 {
					t.Errorf("%s: Hardcover status %d, want 3 (read)", when, ub.Status)
				}
				if n := f.mutations() - sent; n != 0 {
					t.Errorf("%s: %d more writes to Hardcover, want none", when, n)
				}
				if n := f.openConflicts(t); n != 0 {
					t.Errorf("%s: %d open conflicts", when, n)
				}
			}
			check("after the old answer")
			f.drain(t)
			f.refresh(t)
			check("after the next refresh")
		})
	}
}

// The same with Hardcover slow to show the push: every look after the
// rating went out still shows the old entry, so the cache holds the pushed
// rating with Hardcover's old timestamp, the same as the held answer's.
func TestOldRefreshAnswerKeepsPushWhileHardcoverLags(t *testing.T) {
	old := settleWaits
	settleWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { settleWaits = old })

	f := newSyncFixture(t)
	f.book(t, 1, 100)
	f.update(t, 1, store.ReadingUpdate{Status: ptr("reading"), Rating: ptr(3.0)})
	f.drain(t)
	f.refresh(t)

	finish := f.heldRefresh(t, false) // Hardcover answered 3 stars
	f.shelf.mu.Lock()
	f.shelf.stale = 10
	f.shelf.mu.Unlock()
	f.update(t, 1, store.ReadingUpdate{Rating: ptr(4.5)})
	f.drain(t)
	if ub := f.remote(100); ub.Rating == nil || *ub.Rating != 4.5 {
		t.Fatalf("push: Hardcover rating %v", ub.Rating)
	}
	sent := f.mutations()
	finish()
	f.freshAnswers()

	for _, when := range []string{"after the old answer", "after the next refresh"} {
		if l := f.lib(t, 1); l.rating.Float64 != 4.5 {
			t.Errorf("%s: library rating %v, want 4.5", when, l.rating)
		}
		if c := f.cached(t, 100); c.rating.Float64 != 4.5 {
			t.Errorf("%s: cached rating %v, want 4.5", when, c.rating)
		}
		if n := f.mutations() - sent; n != 0 {
			t.Errorf("%s: %d more writes to Hardcover, want none", when, n)
		}
		f.drain(t)
		f.refresh(t)
	}
}

// An edit made on Hardcover after the push, in an answer worked out after
// both, is newer than the pushed entry and comes into the library.
func TestRefreshAfterPushTakesNewerHardcoverEdit(t *testing.T) {
	f := newSyncFixture(t)
	f.book(t, 1, 100)
	f.update(t, 1, store.ReadingUpdate{Status: ptr("reading")})
	f.drain(t)
	f.refresh(t)

	// The shelf answer reaching the server is worked out when it is let go
	// (after the push and the edit below), not when Hardcover was asked.
	f.gate.Replace(func(op string, _ map[string]any) (string, bool) {
		if op != "BookServerUserBooks" {
			return "", false
		}
		f.shelf.mu.Lock()
		defer f.shelf.mu.Unlock()
		var parts []string
		for _, ub := range f.shelf.ubs {
			parts = append(parts, f.shelf.json(ub))
		}
		return `{"data":{"user_books":[` + strings.Join(parts, ",") + `]}}`, true
	})
	finish := f.heldRefresh(t, true)
	f.update(t, 1, store.ReadingUpdate{Status: ptr("read")})
	f.drain(t)
	f.onHardcover(100, func(ub *fakeUB) { ub.Rating = ptr(4.0) }) // rated on Hardcover afterwards
	sent := f.mutations()
	finish()
	f.gate.Replace(nil)

	l := f.lib(t, 1)
	if l.status != "read" || l.rating.Float64 != 4 {
		t.Errorf("library %s, rating %v; want read with Hardcover's 4 stars", l.status, l.rating)
	}
	if c := f.cached(t, 100); c.status != "read" || c.rating.Float64 != 4 {
		t.Errorf("cached %+v, want read with 4 stars", c)
	}
	if n := f.mutations() - sent; n != 0 {
		t.Errorf("%d more writes to Hardcover, want none", n)
	}
}
