package hardcover

import (
	"math"
	"testing"
	"time"
)

// at sets the library's progress of a book that both sides have as reading.
func (f *syncFixture) at(t *testing.T, id int64, percent int, when time.Time) {
	t.Helper()
	f.setLocal(t, id, libState{status: "reading", started: noon(1), progress: ptr(float64(percent) / 100)}, when)
	f.drain(t)
}

// reading shelves book 1 as being read on both sides, without progress.
func (f *syncFixture) reading(t *testing.T, pages int) {
	t.Helper()
	f.linked(t, 1, 100, pages)
	f.shelve(t, 100, hcEntry{status: 2, started: "2026-12-01", at: t0})
	f.agreed(t, 1, 100, map[string]string{"status": "reading", "progress": "", "rating": "", "started": "2026-12-01", "finished": ""})
}

// shown is the progress Hardcover shows, rounded (-1: none).
func (f *syncFixture) shown(hcID int64) int {
	ub := f.remote(hcID)
	if len(ub.Reads) == 0 || ub.Reads[0].Percent == nil {
		return -1
	}
	return int(math.Round(*ub.Reads[0].Percent))
}

// Every new percent goes out, up and down, and rounding to pages never
// sends one twice, whatever the page count (owner, 2026-12-20).
func TestEveryPercentGoesOutOnce(t *testing.T) {
	for _, pages := range []int{7, 25, 99, 250, 903} {
		f := newSyncFixture(t)
		f.shelf.pages = pages
		f.reading(t, pages)
		for i, pc := range []int{1, 2, 33, 34, 35, 89, 90, 89, 91} {
			f.at(t, 1, pc, t0.Add(time.Duration(i+1)*time.Hour))
			want := int(math.Round(float64(pageAt(pc, float64(pages))) / float64(pages) * 100))
			if got := max(f.shown(100), 0); got != want {
				t.Errorf("%d pages, %d %%: Hardcover shows %d %%, want %d", pages, pc, got, want)
			}
			sent := f.shelf.calls["BookServerUpdateRead"]
			if err := f.svc.queueAllLinked(t.Context()); err != nil {
				t.Fatal(err)
			}
			f.drain(t)
			if n := f.shelf.calls["BookServerUpdateRead"]; n != sent {
				t.Errorf("%d pages, %d %%: sent again without a change", pages, pc)
			}
		}
	}
}

// Without pages on the shelf's edition: an audiobook gets seconds, any other
// the pages of another edition, and the shelf keeps its edition. Without any
// page count it says so once (owner, 2026-12-20: think of a fallback).
func TestProgressWithoutPages(t *testing.T) {
	setup := func(t *testing.T, ed fakeEdition, paged int64, bookPages int) *syncFixture {
		f := newSyncFixture(t)
		f.shelf.editions = map[int64]fakeEdition{5: ed, 6: {Pages: 278}}
		f.shelf.paged = paged
		f.reading(t, bookPages)
		f.shelf.mu.Lock()
		for _, ub := range f.shelf.ubs {
			ub.Edition = 5
		}
		f.shelf.mu.Unlock()
		execSQL(t, f.st, `UPDATE hc_user_books SET edition_pages = NULL`)
		return f
	}
	again := func(t *testing.T, f *syncFixture) {
		t.Helper()
		sent := f.shelf.calls["BookServerUpdateRead"]
		if err := f.svc.queueAllLinked(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.drain(t)
		if n := f.shelf.calls["BookServerUpdateRead"]; n != sent {
			t.Error("sent again without a change")
		}
	}
	t.Run("audiobook", func(t *testing.T) {
		f := setup(t, fakeEdition{Seconds: 36108}, 6, 278)
		f.at(t, 1, 50, t0.Add(time.Hour))
		if rd := f.remote(100).Reads[0]; rd.Seconds == nil || *rd.Seconds != 18054 {
			t.Errorf("seconds %v, want 18054", rd.Seconds)
		}
		again(t, f)
		f.at(t, 1, 51, t0.Add(2*time.Hour))
		if got := f.shown(100); got != 51 || f.remote(100).Edition != 5 {
			t.Errorf("shows %d %% on edition %d", got, f.remote(100).Edition)
		}
	})
	t.Run("another edition", func(t *testing.T) {
		f := setup(t, fakeEdition{}, 6, 0)
		for i, pc := range []int{50, 51} {
			f.at(t, 1, pc, t0.Add(time.Duration(i+1)*time.Hour))
			if got := f.shown(100); got != pc || f.remote(100).Edition != 5 {
				t.Errorf("shows %d %% on edition %d, want %d on 5", got, f.remote(100).Edition, pc)
			}
			again(t, f)
		}
	})
	t.Run("another edition, late answers", func(t *testing.T) {
		old := settleWaits
		settleWaits = []time.Duration{0}
		t.Cleanup(func() { settleWaits = old })
		f := setup(t, fakeEdition{}, 6, 0)
		f.shelf.stale = 2 // both looks after a push still show the borrowed edition; seconds later it is right
		for i, pc := range []int{50, 51, 50} {
			f.at(t, 1, pc, t0.Add(time.Duration(i+1)*time.Hour))
			if got := f.shown(100); got != pc || f.remote(100).Edition != 5 {
				t.Errorf("shows %d %% on edition %d, want %d on 5", got, f.remote(100).Edition, pc)
			}
			if n := count(t, f.st, `SELECT count(*) FROM hc_user_books WHERE edition_pages IS NULL`); n != 1 {
				t.Error("the borrowed edition's pages were kept")
			}
		}
	})
	t.Run("giving the edition back fails", func(t *testing.T) {
		f := setup(t, fakeEdition{}, 6, 0)
		f.shelf.failGiveBack = true
		f.at(t, 1, 50, t0.Add(time.Hour))
		if n := count(t, f.st, `SELECT count(*) FROM hc_sync_queue WHERE attempts = 1`); n != 1 {
			t.Error("not queued for another try")
		}
	})
	t.Run("no edition has pages", func(t *testing.T) {
		f := setup(t, fakeEdition{}, 0, 0)
		f.at(t, 1, 50, t0.Add(time.Hour))
		again(t, f)
		if got := f.shown(100); got != -1 {
			t.Errorf("shows %d %%", got)
		}
		if n := count(t, f.st, `SELECT count(*) FROM hc_sync_log WHERE field = 'progress' AND outcome = 'skipped'`); n != 1 {
			t.Errorf("%d notes, want 1", n)
		}
		if n := count(t, f.st, `SELECT count(*) FROM hc_sync_queue`); n != 0 {
			t.Error("still queued")
		}
	})
}

// One percent on and back again goes out both ways, also when Hardcover
// answers with the old progress for a while (seen live 2026-12-20).
func TestProgressBackAfterLateAnswer(t *testing.T) {
	old := settleWaits
	settleWaits = []time.Duration{0}
	t.Cleanup(func() { settleWaits = old })
	f := newSyncFixture(t)
	f.reading(t, 200)
	f.at(t, 1, 89, t0.Add(time.Hour))
	f.shelf.stale = 9 // longer than the sync waits
	for i, pc := range []int{90, 89} {
		f.at(t, 1, pc, t0.Add(time.Duration(i+2)*time.Hour))
		if got := f.shown(100); got != pc {
			t.Errorf("Hardcover shows %d %%, want %d", got, pc)
		}
	}
}
