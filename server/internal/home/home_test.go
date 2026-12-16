package home

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"bookserver/internal/store"
)

func setup(t *testing.T) (*Service, *store.Store, time.Time) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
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

func TestDaysCountEachBookAndDayOnce(t *testing.T) {
	ctx := context.Background()
	s, st, now := setup(t)
	today := now.Format(time.DateOnly)
	yesterday := now.AddDate(0, 0, -1).Format(time.DateOnly)
	at := now.Add(-time.Hour).UTC()

	// Book 1: read from 0 to 50 % today on the Kobo (100 pages); Hardcover
	// journaled the same step as 100 pages. Counts 100, not 200.
	if err := st.UpdateReadingState(ctx, 1, store.ReadingUpdate{Progress: ptr(0.5)}, at); err != nil {
		t.Fatal(err)
	}
	// Book 2: 20 % today (20 pages), only in the library.
	if err := st.UpdateReadingState(ctx, 2, store.ReadingUpdate{Progress: ptr(0.2)}, at); err != nil {
		t.Fatal(err)
	}
	// Book 3: no page count; the day still counts as read.
	if err := st.UpdateReadingState(ctx, 3, store.ReadingUpdate{Progress: ptr(0.3)}, at); err != nil {
		t.Fatal(err)
	}
	_, err := st.W.ExecContext(ctx, `INSERT INTO reading_log (source, at, day, hc_book_id, pages, hc_journal_id) VALUES
		('hardcover', ?, ?, 501, 100, 1),
		('hardcover', ?, ?, 777, 40, 2)`, at, today, at, yesterday)
	if err != nil {
		t.Fatal(err)
	}

	m, err := s.days(ctx, midnight(now).AddDate(0, 0, -6))
	if err != nil {
		t.Fatal(err)
	}
	if d := m[today]; d == nil || d.Pages != 120 || d.Books != 3 {
		t.Fatalf("today = %+v, want 120 pages from 3 books", d)
	}
	if d := m[yesterday]; d == nil || d.Pages != 40 {
		t.Fatalf("yesterday = %+v, want 40 pages (a Hardcover-only book)", d)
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

func TestRediscoverSameAllDay(t *testing.T) {
	ctx := context.Background()
	s, _, _ := setup(t)
	a, total, _, err := s.Rediscover(ctx, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	b, _, _, _ := s.Rediscover(ctx, 2, 0)
	if total != 4 || len(a) != 2 || a[0] != b[0] || a[1] != b[1] {
		t.Fatalf("picks %v then %v of %d", a, b, total)
	}
	c, _, _, _ := s.Rediscover(ctx, 2, 2)
	if c[0] == a[0] || c[0] == a[1] {
		t.Fatalf("offset 2 repeats a pick: %v after %v", c, a)
	}
}

func ptr[T any](v T) *T { return &v }
