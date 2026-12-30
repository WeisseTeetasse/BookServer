package home

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"
	_ "time/tzdata" // Europe/Vienna on any machine

	"bookserver/internal/store"
	"bookserver/internal/store/storetest"
)

// The owner lives in Vienna; widgets work in that time zone.
func vienna(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Vienna")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// newService opens an empty library and a Service whose clock stands at now
// (in now's location).
func newService(t *testing.T, now time.Time) (*Service, *store.Store) {
	t.Helper()
	st, err := storetest.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &Service{Store: st, Now: func() time.Time { return now }, Loc: now.Location()}, st
}

func mustExec(t *testing.T, st *store.Store, q string, args ...any) {
	t.Helper()
	if _, err := st.W.ExecContext(context.Background(), q, args...); err != nil {
		t.Fatal(err)
	}
}

// addBooks adds books 1..n (no page count, added at `added`).
func addBooks(t *testing.T, st *store.Store, n int, added time.Time) {
	t.Helper()
	for i := 1; i <= n; i++ {
		mustExec(t, st, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			i, "u"+string(rune('a'+i)), "Book", "Book", added.UTC(), added.UTC())
	}
}

// setState writes a reading_states row directly (times in UTC, nil = NULL).
func setState(t *testing.T, st *store.Store, book int64, status string, started, finished *time.Time, rating any) {
	t.Helper()
	utc := func(p *time.Time) any {
		if p == nil {
			return nil
		}
		return p.UTC()
	}
	upd := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	mustExec(t, st, `INSERT INTO reading_states (book_id, status, rating, started_at, finished_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		book, status, rating, utc(started), utc(finished), upd)
}

func tp(tm time.Time) *time.Time { return &tm }

// CurrentReads lists every book being read, most recently read (progress) first, with pages and minutes left.
func TestCurrentReads(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, loc)
	s, st := newService(t, now)
	old := now.AddDate(0, -2, 0).UTC()
	mustExec(t, st, `INSERT INTO books (id, uuid, title, sort_title, page_count, hardcover_id, added_at, updated_at) VALUES
		(1, 'u1', 'One', 'One', 200, NULL, ?1, ?1),
		(2, 'u2', 'Two', 'Two', NULL, 900, ?1, ?1),
		(3, 'u3', 'Three', 'Three', NULL, 901, ?1, ?1),
		(4, 'u4', 'Four', 'Four', 50, NULL, ?1, ?1);
		INSERT INTO hc_books (id, title, pages, fetched_at) VALUES (900, 'Two', 999, ?1), (901, 'Three', 120, ?1);
		INSERT INTO hc_user_books (hc_book_id, user_book_id, status, edition_pages, fetched_at) VALUES (900, 1, 'reading', 300, ?1);`, old)

	t0 := now.Add(-5 * time.Hour).UTC()
	t1 := now.Add(-3 * time.Hour).UTC()
	t2 := now.Add(-2 * time.Hour).UTC()
	t3 := now.Add(-1 * time.Hour).UTC()
	reading, read := "reading", "read"
	steps := []struct {
		book int64
		u    store.ReadingUpdate
		at   time.Time
	}{
		{3, store.ReadingUpdate{Status: &reading}, t0},    // started, no progress yet
		{1, store.ReadingUpdate{Progress: ptr(0.25)}, t1}, // read last at t1 ...
		{2, store.ReadingUpdate{Progress: ptr(0.4)}, t2},
		{1, store.ReadingUpdate{Rating: ptr(4.0)}, t3}, // ... rating it is not reading it
		{4, store.ReadingUpdate{Status: &read}, t3},    // finished: not a current read
	}
	for _, sp := range steps {
		if err := st.UpdateReadingState(ctx, sp.book, sp.u, sp.at); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(t, st, `INSERT INTO kobo_reading (book_id, status, remaining_minutes, last_modified) VALUES
		(1, 'Reading', 95, ?), (2, 'Reading', 0, ?)`, t1, t2)

	got, err := s.CurrentReads(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var order []int64
	for _, c := range got {
		order = append(order, c.BookID)
	}
	if !slices.Equal(order, []int64{2, 1, 3}) {
		t.Fatalf("order = %v, want 2, 1, 3 (by last progress)", order)
	}
	two, one, three := got[0], got[1], got[2]
	if !two.LastReadAt.Equal(t2) || !one.LastReadAt.Equal(t1) {
		t.Errorf("last read: book 2 %v (want %v), book 1 %v (want %v)", two.LastReadAt, t2, one.LastReadAt, t1)
	}
	// Page count: the library's, else the Hardcover edition's, else Hardcover's book.
	check := func(name string, c CurrentRead, pages, left int) {
		t.Helper()
		if c.PageCount == nil || *c.PageCount != pages || c.PagesLeft == nil || *c.PagesLeft != left {
			t.Errorf("%s: pages %v left %v, want %d and %d", name, c.PageCount, c.PagesLeft, pages, left)
		}
		if c.StartedAt == nil {
			t.Errorf("%s: no start date", name)
		}
	}
	check("book 1", one, 200, 150)
	check("book 2", two, 300, 180)
	check("book 3", three, 120, 120)
	if one.MinutesLeft == nil || *one.MinutesLeft != 95 {
		t.Errorf("book 1 minutes left = %v, want 95", one.MinutesLeft)
	}
	if two.MinutesLeft != nil || three.MinutesLeft != nil {
		t.Errorf("minutes left without a Kobo estimate: %v %v", two.MinutesLeft, three.MinutesLeft)
	}
}

// Rediscover picks unread books only, leaves out books added in the last 14 days while older ones exist, starts at offset and stays the same all local day.
func TestRediscoverPool(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, loc)
	s, st := newService(t, now)
	addBooks(t, st, 6, now.AddDate(0, 0, -60))
	mustExec(t, st, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (7, 'u7', 'New', 'New', ?1, ?1)`,
		now.AddDate(0, 0, -3).UTC())
	setState(t, st, 3, "want", nil, nil, nil)
	setState(t, st, 5, "reading", tp(now.AddDate(0, 0, -5)), nil, nil)
	setState(t, st, 6, "read", nil, tp(now.AddDate(0, 0, -5)), nil)

	all, total, day, err := s.Rediscover(ctx, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 4 || len(all) != 4 {
		t.Fatalf("picks %v of %d, want the 4 older unread books", all, total)
	}
	sorted := slices.Sorted(slices.Values(all))
	if !slices.Equal(sorted, []int64{1, 2, 3, 4}) {
		t.Fatalf("picks %v, want books 1-4 (no reading, read or recently added ones)", all)
	}
	if want := time.Date(2026, 6, 15, 0, 0, 0, 0, loc); !day.Equal(want) {
		t.Errorf("day = %v, want %v", day, want)
	}
	for off := range 4 {
		got, _, _, _ := s.Rediscover(ctx, 1, off)
		if len(got) != 1 || got[0] != all[off] {
			t.Errorf("offset %d: %v, want %d", off, got, all[off])
		}
	}

	// Early morning and late evening in Vienna are the same day (00:30 is still
	// the day before in UTC).
	for _, hm := range [][2]int{{0, 30}, {23, 59}} {
		other := Service{Store: s.Store, Loc: s.Loc}
		at := time.Date(2026, 6, 15, hm[0], hm[1], 0, 0, loc)
		other.Now = func() time.Time { return at }
		got, _, d, err := other.Rediscover(ctx, 10, 0)
		if err != nil || !slices.Equal(got, all) || !d.Equal(day) {
			t.Errorf("at %02d:%02d: %v on %v, want %v on %v (%v)", hm[0], hm[1], got, d, all, day, err)
		}
	}
}

// Rediscover falls back to recently added books when no older unread book exists, and is empty for an empty library.
func TestRediscoverFallback(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, vienna(t))
	s, st := newService(t, now)
	got, total, _, err := s.Rediscover(ctx, 3, 0)
	if err != nil || len(got) != 0 || total != 0 {
		t.Fatalf("empty library: %v %d %v", got, total, err)
	}
	addBooks(t, st, 3, now.AddDate(0, 0, -2))
	got, total, _, err = s.Rediscover(ctx, 5, 0)
	if err != nil || total != 3 || len(got) != 3 {
		t.Fatalf("only new books: %v of %d (%v), want all 3", got, total, err)
	}
}

// OnThisDay looks at the week around the same date years back, in local time, across year ends and leap days.
func TestOnThisDay(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, loc) }

	t.Run("year boundary", func(t *testing.T) {
		s, st := newService(t, at(2027, 1, 2, 12, 0))
		addBooks(t, st, 6, at(2025, 1, 1, 0, 0))
		setState(t, st, 1, "read", tp(at(2025, 12, 1, 9, 0)), tp(at(2025, 12, 30, 0, 10)), nil) // Dec 29 in UTC
		setState(t, st, 2, "read", tp(at(2025, 12, 1, 9, 0)), tp(at(2025, 12, 29, 23, 30)), nil)
		setState(t, st, 3, "read", tp(at(2025, 12, 1, 9, 0)), tp(at(2026, 1, 5, 23, 30)), nil)
		setState(t, st, 4, "read", tp(at(2025, 12, 1, 9, 0)), tp(at(2026, 1, 6, 0, 30)), nil) // Jan 5 in UTC
		setState(t, st, 5, "reading", tp(at(2026, 1, 1, 10, 0)), nil, nil)
		setState(t, st, 6, "reading", tp(at(2025, 11, 1, 10, 0)), nil, nil)

		got, err := s.OnThisDay(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Day.Equal(at(2026, 1, 2, 0, 0)) || !got.From.Equal(at(2025, 12, 30, 0, 0)) || !got.To.Equal(at(2026, 1, 5, 0, 0)) {
			t.Fatalf("window %v .. %v around %v", got.From, got.To, got.Day)
		}
		if !slices.Equal(got.Finished, []int64{1, 3}) {
			t.Errorf("finished = %v, want 1 and 3 (local days Dec 30 and Jan 5)", got.Finished)
		}
		if !slices.Equal(got.Started, []int64{5}) {
			t.Errorf("started = %v, want 5", got.Started)
		}
		if !slices.Equal(got.Reading, []int64{6, 4}) {
			t.Errorf("reading = %v, want 6 then 4 (by start)", got.Reading)
		}
	})

	t.Run("from a leap day", func(t *testing.T) {
		s, st := newService(t, at(2028, 2, 29, 12, 0))
		addBooks(t, st, 2, at(2025, 1, 1, 0, 0))
		setState(t, st, 1, "read", tp(at(2027, 2, 20, 9, 0)), tp(at(2027, 2, 28, 12, 0)), nil)
		setState(t, st, 2, "read", tp(at(2027, 2, 20, 9, 0)), tp(at(2027, 3, 1, 12, 0)), nil)
		got, err := s.OnThisDay(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Day.Equal(at(2027, 2, 28, 0, 0)) && !got.Day.Equal(at(2027, 3, 1, 0, 0)) {
			t.Errorf("day = %v, want Feb 28 or Mar 1 2027", got.Day)
		}
		if !got.From.AddDate(0, 0, 6).Equal(got.To) {
			t.Errorf("window %v .. %v is not a week", got.From, got.To)
		}
		if !slices.Equal(got.Finished, []int64{1, 2}) {
			t.Errorf("finished = %v, want both books around the missing Feb 29", got.Finished)
		}
	})

	t.Run("to a leap day", func(t *testing.T) {
		s, st := newService(t, at(2029, 3, 1, 12, 0))
		addBooks(t, st, 1, at(2025, 1, 1, 0, 0))
		setState(t, st, 1, "read", tp(at(2028, 2, 1, 9, 0)), tp(at(2028, 2, 29, 21, 0)), nil)
		got, err := s.OnThisDay(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Day.Equal(at(2028, 3, 1, 0, 0)) || !slices.Equal(got.Finished, []int64{1}) {
			t.Errorf("day %v finished %v, want Mar 1 2028 with the book finished on Feb 29", got.Day, got.Finished)
		}
		s.Now = func() time.Time { return at(2032, 2, 29, 8, 0) }
		got, err = s.OnThisDay(ctx, 4)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Day.Equal(at(2028, 2, 29, 0, 0)) || !slices.Equal(got.Finished, []int64{1}) {
			t.Errorf("four years back from Feb 29: day %v finished %v", got.Day, got.Finished)
		}
	})
}

// FinishedIn counts a book in the year of its local (Vienna) finish date, only for read books; year 0 is this year.
func TestFinishedInLocalYear(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, loc) }
	s, st := newService(t, at(2027, 1, 10, 12, 0))
	addBooks(t, st, 5, at(2025, 1, 1, 0, 0))
	setState(t, st, 1, "read", nil, tp(at(2026, 12, 31, 23, 30)), nil) // 22:30 UTC, still 2026
	setState(t, st, 2, "read", nil, tp(at(2027, 1, 1, 0, 30)), nil)    // Dec 31 23:30 UTC, but 2027 here
	setState(t, st, 3, "read", nil, tp(at(2026, 6, 1, 12, 0)), nil)
	setState(t, st, 4, "dnf", nil, tp(at(2026, 7, 1, 12, 0)), nil)
	setState(t, st, 5, "reading", tp(at(2026, 5, 1, 12, 0)), nil, nil)

	got, year, err := s.FinishedIn(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if year != 2027 || len(got) != 1 || got[0].BookID != 2 {
		t.Fatalf("this year: %d %+v, want 2027 with book 2", year, got)
	}
	got, year, err = s.FinishedIn(ctx, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if year != 2026 || len(got) != 2 || got[0].BookID != 3 || got[1].BookID != 1 {
		t.Fatalf("2026: %+v, want books 3 then 1", got)
	}
	if !got[1].At.Equal(at(2026, 12, 31, 23, 30)) {
		t.Errorf("finish time %v", got[1].At)
	}
}
