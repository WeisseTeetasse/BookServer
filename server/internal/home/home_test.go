package home

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"bookserver/internal/store"
	"bookserver/internal/store/storetest"
)

func setup(t *testing.T) (*Service, *store.Store, time.Time) {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	loc := time.FixedZone("test", 3600)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, loc)
	old := now.AddDate(-1, 0, 0).UTC()
	_, err = st.W.ExecContext(ctx, `
		INSERT INTO books (id, uuid, title, sort_title, page_count, hardcover_id, added_at, updated_at) VALUES
		  (1, 'u1', 'One', 'One', 200, 501, ?, ?),
		  (2, 'u2', 'Two', 'Two', 100, NULL, ?, ?),
		  (3, 'u3', 'Three', 'Three', NULL, NULL, ?, ?),
		  (4, 'u4', 'Four', 'Four', 300, NULL, ?, ?)`,
		old, old, old, old, old, old, old, old)
	if err != nil {
		t.Fatal(err)
	}
	return &Service{Store: st, Now: func() time.Time { return now }, Loc: loc}, st, now
}

// koboReport stores what a Kobo reported for a book, as the Kobo sync does.
func koboReport(t *testing.T, st *store.Store, book int64, percent float64, at time.Time) {
	t.Helper()
	if _, err := st.W.Exec(`INSERT INTO kobo_reading (book_id, status, progress_percent, last_modified) VALUES (?, 'Reading', ?, ?)
		ON CONFLICT (book_id) DO UPDATE SET progress_percent = excluded.progress_percent, last_modified = excluded.last_modified`,
		book, percent, at); err != nil {
		t.Fatal(err)
	}
}

// Pages read come from a Kobo's progress steps and Hardcover's journal, each
// book and day once; not from a Kobo's first report or books marked read.
func TestDaysCountEachBookAndDayOnce(t *testing.T) {
	ctx := context.Background()
	s, st, now := setup(t)
	today := now.Format(time.DateOnly)
	yesterday := now.AddDate(0, 0, -1).Format(time.DateOnly)
	at := now.Add(-time.Hour).UTC()

	// Book 1: first report at 10 % yesterday (read before: no step), then
	// 60 % today: 100 of its 200 pages.
	koboReport(t, st, 1, 10, now.AddDate(0, 0, -1).UTC())
	koboReport(t, st, 1, 60, at)
	// Book 2: 20 % today on the Kobo (20 pages); going back writes nothing.
	koboReport(t, st, 2, 0, at.Add(-time.Minute))
	koboReport(t, st, 2, 20, at)
	koboReport(t, st, 2, 5, at.Add(time.Minute))
	// Book 3: no page count; the day still counts as read.
	koboReport(t, st, 3, 0, at.Add(-time.Minute))
	koboReport(t, st, 3, 30, at)
	// Book 4 (300 pages): marked read here, and set to 100 % from Hardcover:
	// no reading done.
	if err := st.UpdateReadingState(ctx, 4, store.ReadingUpdate{Status: ptr("read")}, at); err != nil {
		t.Fatal(err)
	}
	// Hardcover's journal: the same step of book 1, and a book only there.
	if _, err := st.W.ExecContext(ctx, `INSERT INTO reading_log (source, at, day, hc_book_id, pages, hc_journal_id) VALUES
		('hardcover', ?, ?, 501, 100, 1),
		('hardcover', ?, ?, 777, 40, 2)`, at, today, at, yesterday); err != nil {
		t.Fatal(err)
	}

	m, err := s.days(ctx, midnight(now).AddDate(0, 0, -6))
	if err != nil {
		t.Fatal(err)
	}
	if d := m[today]; d == nil || d.Pages != 120 || d.Books != 3 {
		t.Fatalf("today = %+v, want 120 pages from 3 books", d)
	}
	if d := m[yesterday]; d == nil || d.Pages != 40 || d.Books != 1 {
		t.Fatalf("yesterday = %+v, want 40 pages of the Hardcover-only book", d)
	}

	sk, err := s.Streak(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if sk.Current != 2 || sk.Longest != 2 || len(sk.Days) != 2 {
		t.Fatalf("streak = %+v", sk)
	}
}

func TestPace(t *testing.T) {
	today := time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC) // day 183 of 365
	p := PaceOf(Goal{Goal: 24, Progress: 10, StartDate: "2026-01-01", EndDate: "2026-12-31"}, today)
	if p.Expected != 12 || p.Ahead != -2 {
		t.Fatalf("pace = %+v, want expected 12, 2 behind", p)
	}
}

func ptr[T any](v T) *T { return &v }
