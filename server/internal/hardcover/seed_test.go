package hardcover

import (
	"database/sql"
	"testing"
	"time"
)

// Progress taken over from Hardcover once (seed.go, owner 2026-12-18).

type seedRow struct {
	progress, seed sql.NullFloat64
	seededAt       sql.NullTime
}

func (f *syncFixture) seedOf(t *testing.T, id int64) seedRow {
	t.Helper()
	var r seedRow
	if err := f.st.R.QueryRow(`SELECT progress, progress_seed, progress_seeded_at FROM reading_states WHERE book_id = ?`, id).
		Scan(&r.progress, &r.seed, &r.seededAt); err != nil {
		t.Fatal(err)
	}
	return r
}

func (f *syncFixture) logRows(t *testing.T, id int64) int {
	t.Helper()
	var n int
	if err := f.st.R.QueryRow(`SELECT count(*) FROM reading_log WHERE book_id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A newly linked book that Hardcover has as "reading" at 40 % becomes
// reading here at 40 %, marked as taken over; nothing goes back to Hardcover
// and the reading stats get no "read today" step for it.
func TestSeedOnFirstLink(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 2, started: "2026-12-01", pages: ptr(80), at: t0})

	f.syncNow(t, 1)
	r := f.lib(t, 1)
	if r.status != "reading" || !r.progress.Valid || r.progress.Float64 != 0.4 {
		t.Fatalf("library: %s %v, want reading at 0.4", r.status, r.progress)
	}
	s := f.seedOf(t, 1)
	if !s.seed.Valid || s.seed.Float64 != 0.4 || !s.seededAt.Valid {
		t.Errorf("seed %v at %v, want 0.4 marked", s.seed, s.seededAt)
	}
	if n := f.mutations(); n != 0 {
		t.Errorf("%d writes to Hardcover", n)
	}
	if n := f.logRows(t, 1); n != 0 {
		t.Errorf("%d reading_log rows for a taken-over value", n)
	}
	if v, _ := f.baseOf(t, 1, "progress"); v != "40" {
		t.Errorf("agreed progress %q, want 40", v)
	}
	// Comparing again changes nothing.
	f.syncNow(t, 1)
	if n := f.mutations(); n != 0 {
		t.Errorf("%d writes to Hardcover on the second compare", n)
	}
}

// "Paused" counts as reading for the seed too.
func TestSeedPaused(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 4, started: "2026-12-01", pages: ptr(50), at: t0})
	f.syncNow(t, 1)
	if r := f.lib(t, 1); r.status != "reading" || r.progress.Float64 != 0.25 {
		t.Fatalf("library: %s %v, want reading at 0.25", r.status, r.progress)
	}
}

func TestSeedNotTaken(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *syncFixture)
	}{
		{"progress here already", func(f *syncFixture) {
			f.shelve(t, 100, hcEntry{status: 2, started: "2026-12-01", pages: ptr(80), at: t0})
			f.agreed(t, 1, 100, kv{"status": "reading", "progress": "10", "rating": "", "started": "2026-12-01", "finished": ""})
			f.setLocal(t, 1, libState{status: "reading", progress: ptr(0.1), started: noon(1)}, t0)
		}},
		{"a Kobo reported progress", func(f *syncFixture) {
			f.shelve(t, 100, hcEntry{status: 2, started: "2026-12-01", pages: ptr(80), at: t0})
			f.setLocal(t, 1, libState{status: "reading", started: noon(1)}, t0)
			execSQL(t, f.st, `INSERT INTO kobo_reading (book_id, status, progress_percent, last_modified) VALUES (1, 'Reading', 3, ?)`, t0)
		}},
		{"read on Hardcover", func(f *syncFixture) {
			f.shelve(t, 100, hcEntry{status: 3, started: "2026-12-01", finished: "2026-12-10", pages: ptr(200), at: t0})
		}},
		{"want on Hardcover", func(f *syncFixture) {
			f.shelve(t, 100, hcEntry{status: 1, at: t0})
		}},
		{"no progress on Hardcover", func(f *syncFixture) {
			f.shelve(t, 100, hcEntry{status: 2, started: "2026-12-01", at: t0})
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newSyncFixture(t)
			f.linked(t, 1, 100, 200)
			c.setup(f)
			f.syncNow(t, 1)
			var seededAt sql.NullTime
			err := f.st.R.QueryRow(`SELECT progress_seeded_at FROM reading_states WHERE book_id = 1`).Scan(&seededAt)
			if err != nil && err != sql.ErrNoRows {
				t.Fatal(err)
			}
			if seededAt.Valid {
				t.Errorf("seeded: %+v", f.seedOf(t, 1))
			}
		})
	}
}

// Taken over once only: a status change ends the guard, and the book is not
// seeded again when it is back to reading with no progress.
func TestSeedOnlyOnce(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 2, started: "2026-12-01", pages: ptr(80), at: t0})
	f.syncNow(t, 1)

	// Want to read here (clears progress), then reading again.
	f.setLocal(t, 1, libState{status: "want"}, t0.Add(time.Hour))
	if s := f.seedOf(t, 1); s.seed.Valid || !s.seededAt.Valid {
		t.Fatalf("after status change: seed %v at %v, want cleared but still marked", s.seed, s.seededAt)
	}
	f.setLocal(t, 1, libState{status: "reading", started: noon(2)}, t0.Add(2*time.Hour))
	if _, err := f.svc.SeedProgress(t.Context(), 0, DefaultSyncSettings()); err != nil {
		t.Fatal(err)
	}
	if s := f.seedOf(t, 1); s.progress.Valid || s.seed.Valid {
		t.Errorf("seeded again: %+v", s)
	}
}
