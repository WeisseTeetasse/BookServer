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
	if _, err := st.W.Exec(`INSERT INTO reading_states (book_id, status, updated_at) VALUES (?, 'reading', ?)
		ON CONFLICT (book_id) DO UPDATE SET status = 'reading'`, book, at); err != nil {
		t.Fatal(err)
	}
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

// Looks are time the Kobo spent, but not reading: not in the total here, not
// on the book page.
func TestLooksAreNotReadingTime(t *testing.T) {
	ctx := context.Background()
	s, st, now := setup(t)
	mustExec(t, st, `INSERT INTO kobo_reading (book_id, status, spent_minutes, look_minutes, last_modified) VALUES
		(1, 'Reading', 100, 12, ?1), (2, 'Reading', 4, 4, ?1), (3, 'Reading', 2, 9, ?1)`, now.UTC())
	got, err := s.Stats(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.KoboMinutesAll != 88 {
		t.Errorf("all reading time %d min, want 88", got.KoboMinutesAll)
	}
	bs, err := s.BookStats(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if bs.MinutesSpent != 88 {
		t.Errorf("book page: %v min, want 88", bs.MinutesSpent)
	}
}

// After a jump the pages are an estimate from the minutes. Hardcover's journal
// has the jump, which must not win.
func TestEstimatedPagesWinOverTheJournal(t *testing.T) {
	ctx := context.Background()
	s, st, now := setup(t)
	at, today := now.Add(-time.Hour).UTC(), now.Format(time.DateOnly)
	mustExec(t, st, `INSERT INTO reading_log (source, at, book_id, progress_was, progress, estimated) VALUES ('library', ?, 1, 0, 0.02, 1)`, at)
	mustExec(t, st, `INSERT INTO reading_log (source, at, day, hc_book_id, pages, hc_journal_id) VALUES ('hardcover', ?, ?, 501, 180, 1)`, at, today)
	m, err := s.days(ctx, midnight(now))
	if err != nil {
		t.Fatal(err)
	}
	if d := m[today]; d == nil || d.Pages != 4 || d.Books != 1 {
		t.Errorf("today %+v, want 4 of 200 pages from 1 book", d)
	}
}
