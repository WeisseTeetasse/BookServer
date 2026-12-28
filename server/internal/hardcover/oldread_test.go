package hardcover

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Reading a book again: the finished read on Hardcover keeps its dates and
// pages, however late Hardcover's answers are.

// rereadFixture is a book finished in November here and on Hardcover.
func rereadFixture(t *testing.T) *syncFixture {
	old := settleWaits
	settleWaits = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { settleWaits = old })
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 3, started: "2026-11-02", finished: "2026-11-20", pages: ptr(200), at: t0})
	f.agreed(t, 1, 100, kv{"status": "read", "progress": "100", "rating": "", "started": "2026-11-02", "finished": "2026-11-20"})
	return f
}

// wantReads checks the reads on Hardcover, newest first.
func (f *syncFixture) wantReads(t *testing.T, want ...[3]any) {
	t.Helper()
	str := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	var got [][3]any
	for _, r := range f.remote(100).Reads {
		pages := 0
		if r.Pages != nil {
			pages = *r.Pages
		}
		got = append(got, [3]any{str(r.Started), str(r.Finished), pages})
	}
	if len(got) != len(want) {
		t.Fatalf("reads on Hardcover: %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("read %d on Hardcover: %v, want %v", i, got[i], want[i])
		}
	}
}

var november = [3]any{"2026-11-02", "2026-11-20", 200}

func TestRereadKeepsTheOldRead(t *testing.T) {
	for name, set := range map[string]func(*fakeShelf){
		"answers at once":    func(*fakeShelf) {},
		"one old answer":     func(s *fakeShelf) { s.stale = 1 },
		"opens no read":      func(s *fakeShelf) { s.opensNone = true },
		"late, and no read ": func(s *fakeShelf) { s.stale, s.opensNone = 1, true },
	} {
		t.Run(name, func(t *testing.T) {
			f := rereadFixture(t)
			set(f.shelf)
			f.setLocal(t, 1, libState{status: "reading", progress: ptr(0.05), started: noon(18)}, t0.Add(time.Hour))
			f.syncNow(t, 1)
			f.wantReads(t, [3]any{"2026-12-18", "", 10}, november)
			f.syncNow(t, 1)
			f.wantReads(t, [3]any{"2026-12-18", "", 10}, november)
		})
	}
}

// Hardcover shows the old entry for longer than the sync looks: nothing is
// written, and the next try finds the new read.
func TestRereadWaitsForHardcover(t *testing.T) {
	f := rereadFixture(t)
	f.shelf.stale = 10
	f.setLocal(t, 1, libState{status: "reading", progress: ptr(0.05), started: noon(18)}, t0.Add(time.Hour))
	ctx := context.Background()
	st, err := f.svc.SyncSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.syncBook(ctx, 1, st, true); !errors.Is(err, errOldAnswer) {
		t.Fatalf("sync: %v, want %v", err, errOldAnswer)
	}
	if reads := f.remote(100).Reads; len(reads) != 2 || *reads[1].Finished != "2026-11-20" || *reads[1].Started != "2026-11-02" {
		t.Fatalf("Hardcover: %+v", reads)
	}
	if r := f.lib(t, 1); r.status != "reading" {
		t.Fatalf("library: %s", r.status)
	}
	f.shelf.mu.Lock()
	f.shelf.stale, f.shelf.behind = 0, nil
	f.shelf.mu.Unlock()
	f.syncNow(t, 1)
	f.wantReads(t, [3]any{"2026-12-18", "", 10}, november)
}

// Put back to Want to read, then read from start to finish before Hardcover
// heard of it.
func TestReadAgainFromWantKeepsTheOldRead(t *testing.T) {
	for _, stale := range []int{0, 1} {
		f := rereadFixture(t)
		f.shelf.stale = stale
		f.shelf.mu.Lock()
		for _, ub := range f.shelf.ubs {
			ub.Status = 1
		}
		f.shelf.mu.Unlock()
		execSQL(t, f.st, `UPDATE hc_user_books SET status = 'want'`)
		execSQL(t, f.st, `UPDATE hc_sync_base SET status = 'want', progress = '', started_on = '', finished_on = ''`)
		f.setLocal(t, 1, libState{status: "read", progress: ptr(1.0), started: noon(10), finished: noon(18)}, t0.Add(time.Hour))
		f.syncNow(t, 1)
		f.wantReads(t, [3]any{"2026-12-10", "2026-12-18", 200}, november)
	}
}

// The status reached Hardcover earlier, without the dates and pages (their
// rules were off, or a refresh came before the retry): the cached read is
// still the one finished before.
func TestRereadSentInTwoSteps(t *testing.T) {
	for _, opensNone := range []bool{false, true} {
		for _, raw := range []int{2, 4} { // reading, paused
			f := rereadFixture(t)
			f.shelf.opensNone = opensNone
			f.setLocal(t, 1, libState{status: "reading", progress: ptr(0.05), started: noon(18)}, t0.Add(time.Hour))
			f.rules(t, func(s *SyncSettings) { s.Dates, s.Progress = DirOff, DirOff })
			f.syncNow(t, 1)
			f.shelf.mu.Lock()
			for _, ub := range f.shelf.ubs {
				ub.Status = raw
			}
			f.shelf.mu.Unlock()
			execSQL(t, f.st, `UPDATE hc_user_books SET status = ?`, statusByID[raw])
			f.rules(t, func(s *SyncSettings) { s.Dates, s.Progress = DirTo, DirTo })
			for range 2 {
				f.syncNow(t, 1)
				f.wantReads(t, [3]any{"2026-12-18", "", 10}, november)
			}
		}
	}
}

// Begun again and given up before Hardcover heard of it.
func TestRereadGivenUpKeepsTheOldRead(t *testing.T) {
	f := rereadFixture(t)
	f.setLocal(t, 1, libState{status: "dnf", progress: ptr(0.05), started: noon(18)}, t0.Add(time.Hour))
	for range 2 {
		f.syncNow(t, 1)
		f.wantReads(t, [3]any{"2026-12-18", "", 10}, november)
	}
}

// A first read: while Hardcover still shows the old status, the read it opens
// may only be late. Adding one would leave two.
func TestFirstReadIsNotAddedTwice(t *testing.T) {
	old := settleWaits
	settleWaits = []time.Duration{time.Millisecond}
	t.Cleanup(func() { settleWaits = old })
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 1, at: t0})
	f.agreed(t, 1, 100, kv{"status": "want", "progress": "", "rating": "", "started": "", "finished": ""})
	f.shelf.stale = 10
	f.setLocal(t, 1, libState{status: "reading", progress: ptr(0.05), started: noon(18)}, t0.Add(time.Hour))
	ctx := context.Background()
	st, err := f.svc.SyncSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.syncBook(ctx, 1, st, true); !errors.Is(err, errOldAnswer) {
		t.Fatalf("sync: %v, want %v", err, errOldAnswer)
	}
	if n := len(f.remote(100).Reads); n != 1 {
		t.Fatalf("%d reads on Hardcover, want the one it opened", n)
	}
	f.shelf.mu.Lock()
	f.shelf.stale, f.shelf.behind = 0, nil
	f.shelf.mu.Unlock()
	f.syncNow(t, 1)
	f.wantReads(t, [3]any{"2026-12-18", "", 10})
}
