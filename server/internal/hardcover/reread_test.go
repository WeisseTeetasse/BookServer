package hardcover

import (
	"testing"
	"time"
)

// BS-10: a book read here and on Hardcover is started again on Hardcover.
// The pull follows the library's own rule for reading a book again: the old
// read's progress, start and finish are gone; the start is the new read's on
// Hardcover, or none. Nothing made up goes back to Hardcover.

// readOnBothSides is book 1, read from 2 to 20 November on both sides,
// agreed, with Hardcover's read at 100 %.
func (f *syncFixture) readOnBothSides(t *testing.T) {
	t.Helper()
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 3, started: "2026-11-02", finished: "2026-11-20", pages: ptr(200), at: t0})
	started := time.Date(2026, 11, 2, 12, 0, 0, 0, time.Local)
	finished := time.Date(2026, 11, 20, 12, 0, 0, 0, time.Local)
	f.setLocal(t, 1, libState{status: "read", progress: ptr(1.0), started: &started, finished: &finished}, t0)
	f.agreed(t, 1, 100, map[string]string{"status": "read", "progress": "100", "rating": "",
		"started": "2026-11-02", "finished": "2026-11-20"})
	f.syncNow(t, 1)
	if n := f.mutations(); n != 0 {
		t.Fatalf("setup: %d writes to Hardcover", n)
	}
}

// rereadOnHardcover marks the book reading on Hardcover, which opens a new
// read started today; change adjusts that read.
func (f *syncFixture) rereadOnHardcover(change func(rd *fakeRead)) {
	f.onHardcover(100, func(ub *fakeUB) {
		f.shelf.setStatus(ub, 2)
		if change != nil {
			change(f.shelf.open(ub))
		}
	})
}

// afterReread checks the library, then that nothing goes to Hardcover on the
// next push and refresh.
func (f *syncFixture) afterReread(t *testing.T, started string, progress *float64) {
	t.Helper()
	l := f.lib(t, 1)
	if l.status != "reading" {
		t.Errorf("library status %q, want reading", l.status)
	}
	switch {
	case progress == nil && l.progress.Valid:
		t.Errorf("library progress %v, want none (the old read was at 100 %%)", l.progress.Float64)
	case progress != nil && (!l.progress.Valid || l.progress.Float64 != *progress):
		t.Errorf("library progress %v, want %v", l.progress, *progress)
	}
	if got := localDate(l.started); got != started {
		t.Errorf("library start %q, want %q (the old read began 2026-11-02)", got, started)
	}
	if l.finished.Valid {
		t.Errorf("library finish %v, want none", l.finished.Time)
	}
	sent := f.mutations()
	f.drainDue(t)
	f.refresh(t)
	if n := f.mutations() - sent; n != 0 {
		t.Errorf("%d writes to Hardcover after the reread came in, want none", n)
	}
	rd := f.remote(100).Reads[0]
	if rd.Finished != nil || rd.Pages != nil {
		t.Errorf("Hardcover's new read changed: finished %v, pages %v", rd.Finished, rd.Pages)
	}
}

// The new read on Hardcover starts today: so does the library's.
func TestRereadFromHardcoverStartsOver(t *testing.T) {
	f := newSyncFixture(t)
	f.readOnBothSides(t)
	f.rereadOnHardcover(nil)
	f.refresh(t)
	f.afterReread(t, f.shelf.today(), nil)
}

// The new read has no start date on Hardcover, and dates only go to
// Hardcover: the library's start is none, not the old read's.
func TestRereadFromHardcoverWithoutStartDate(t *testing.T) {
	f := newSyncFixture(t)
	f.rules(t, func(s *SyncSettings) { s.Dates = DirTo })
	f.readOnBothSides(t)
	f.rereadOnHardcover(func(rd *fakeRead) { rd.Started = nil })
	f.refresh(t)
	f.afterReread(t, "", nil)
}

// The new read is at 30 % on Hardcover, no Kobo has reported on the book
// and its progress was never taken over: it is taken over once (seed.go).
func TestRereadFromHardcoverTakesItsProgress(t *testing.T) {
	f := newSyncFixture(t)
	f.readOnBothSides(t)
	f.rereadOnHardcover(func(rd *fakeRead) { rd.Pages = ptr(60) })
	f.refresh(t)
	if s := f.seedOf(t, 1); !s.seed.Valid || s.seed.Float64 != 0.3 {
		t.Errorf("progress seed %v, want 0.3", s.seed)
	}
	l := f.lib(t, 1)
	if !l.progress.Valid || l.progress.Float64 != 0.3 {
		t.Errorf("library progress %v, want 0.3", l.progress)
	}
	sent := f.mutations()
	f.drainDue(t)
	f.refresh(t)
	if n := f.mutations() - sent; n != 0 {
		t.Errorf("%d writes to Hardcover after the reread came in, want none", n)
	}
}
