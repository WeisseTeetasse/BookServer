package hardcover

import (
	"testing"
	"time"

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
