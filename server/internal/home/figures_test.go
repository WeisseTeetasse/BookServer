package home

import (
	"context"
	"slices"
	"testing"
	"time"

	"bookserver/internal/store"
)

// finishedOnHC puts a read book on the Hardcover shelves (dates as Hardcover sends them: midnight UTC; "" = none).
func finishedOnHC(t *testing.T, st *store.Store, id int64, started, finished, authors string, pages int) {
	t.Helper()
	day := func(d string) any {
		if d == "" {
			return nil
		}
		v, err := time.Parse(time.DateOnly, d)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mustExec(t, st, `INSERT INTO hc_books (id, title, authors, pages, fetched_at) VALUES (?, 'x', ?, ?, ?)`, id, authors, pages, now)
	mustExec(t, st, `INSERT INTO hc_user_books (hc_book_id, user_book_id, status, started_at, finished_at, fetched_at) VALUES (?, ?, 'read', ?, ?, ?)`,
		id, id, day(started), day(finished), now)
}

// Reading time: minutes per month of the calendar year, and a daily average from the first day with minutes (days without reading count).
func TestStatsReadingTime(t *testing.T) {
	loc := vienna(t)
	s, st := newService(t, time.Date(2026, 6, 15, 12, 0, 0, 0, loc))
	addBooks(t, st, 1, time.Date(2025, 1, 1, 0, 0, 0, 0, loc))
	minutes := func(at time.Time, n int) {
		mustExec(t, st, `INSERT INTO reading_log (source, at, book_id, minutes) VALUES ('library', ?, 1, ?)`, at.UTC(), n)
	}
	minutes(time.Date(2025, 12, 31, 23, 30, 0, 0, loc), 500) // last year
	minutes(time.Date(2026, 6, 1, 0, 30, 0, 0, loc), 60)     // still May in UTC
	minutes(time.Date(2026, 6, 10, 20, 0, 0, 0, loc), 30)
	minutes(time.Date(2026, 5, 27, 20, 0, 0, 0, loc), 10) // the first day: 20 days up to June 15

	got, err := s.Stats(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.YearMinutes != 100 || got.MinutesPerDay != 5 {
		t.Errorf("year %d min, %v a day; want 100 and 100/20 = 5", got.YearMinutes, got.MinutesPerDay)
	}
	if len(got.MonthMinutes) != 12 || got.MonthMinutes[0].Month != "2026-01" || got.MonthMinutes[11].Month != "2026-12" {
		t.Fatalf("months = %+v, want January to December 2026", got.MonthMinutes)
	}
	for _, m := range got.MonthMinutes {
		if want := map[string]int{"2026-05": 10, "2026-06": 90}[m.Month]; m.Minutes != want {
			t.Errorf("%s: %d minutes, want %d", m.Month, m.Minutes, want)
		}
	}
}

// With nothing read there are no made-up figures: no average, no fastest book, no authors, but all months and buckets at zero.
func TestStatsFiguresEmpty(t *testing.T) {
	s, _ := newService(t, time.Date(2026, 6, 15, 12, 0, 0, 0, vienna(t)))
	got, err := s.Stats(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.MinutesPerDay != 0 || len(got.MonthMinutes) != 12 || len(got.TopAuthors) != 0 {
		t.Errorf("per day %v, %d months, authors %v", got.MinutesPerDay, len(got.MonthMinutes), got.TopAuthors)
	}
	if ft := got.FinishTime; ft.Books != 0 || ft.AverageDays != 0 || ft.FastestDays != 0 || len(ft.Buckets) != 6 {
		t.Errorf("finish time = %+v", ft)
	}
}

// Finish time counts this year's finished books that have a start date, start and finish day included.
func TestStatsFinishTime(t *testing.T) {
	loc := vienna(t)
	s, st := newService(t, time.Date(2026, 6, 15, 12, 0, 0, 0, loc))
	finishedOnHC(t, st, 1, "2026-03-01", "2026-03-01", `[]`, 0) // one day
	finishedOnHC(t, st, 2, "2025-12-29", "2026-01-04", `[]`, 0) // 7 days, started last year
	finishedOnHC(t, st, 3, "2026-03-25", "2026-04-01", `[]`, 0) // 8 days across the clock change
	finishedOnHC(t, st, 4, "", "2026-04-02", `[]`, 0)           // no start date
	finishedOnHC(t, st, 5, "2026-04-10", "2026-04-02", `[]`, 0) // dates the wrong way round
	finishedOnHC(t, st, 6, "2025-11-01", "2025-11-02", `[]`, 0) // last year
	// A library read that Hardcover doesn't have: 44 days.
	addBooks(t, st, 1, time.Date(2025, 1, 1, 0, 0, 0, 0, loc))
	setState(t, st, 1, "read", tp(time.Date(2026, 4, 1, 22, 0, 0, 0, loc)), tp(time.Date(2026, 5, 14, 1, 0, 0, 0, loc)), nil)

	got, err := s.Stats(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	ft := got.FinishTime
	if ft.Books != 4 || ft.AverageDays != 15 || ft.FastestDays != 1 { // (1 + 7 + 8 + 44) / 4
		t.Errorf("finish time = %+v, want 4 books, 15 days on average, fastest 1", ft)
	}
	want := []FinishBucket{{1, 7, 2}, {8, 14, 1}, {15, 21, 0}, {22, 28, 0}, {29, 42, 0}, {43, 0, 1}}
	if !slices.Equal(ft.Buckets, want) {
		t.Errorf("buckets = %v, want %v", ft.Buckets, want)
	}
}

// Each bucket takes books up to and including its last day.
func TestFinishTimeBuckets(t *testing.T) {
	ft := finishTimeOf([]int{7, 8, 14, 15, 21, 22, 28, 29, 42, 43, 400})
	var got []int
	for _, b := range ft.Buckets {
		got = append(got, b.Books)
	}
	if !slices.Equal(got, []int{1, 2, 2, 2, 2, 2}) {
		t.Errorf("books per bucket = %v", got)
	}
}

// Top authors: most books this year first, a tie goes to the most pages; every co-author counts; at most four;
// the library's and Hardcover's spelling of one name are one author.
func TestStatsTopAuthors(t *testing.T) {
	loc := vienna(t)
	s, st := newService(t, time.Date(2026, 6, 15, 12, 0, 0, 0, loc))
	finishedOnHC(t, st, 1, "", "2026-01-05", `["A. B. Short"]`, 100)
	finishedOnHC(t, st, 2, "", "2026-01-06", `["A.B. Short"]`, 100)
	finishedOnHC(t, st, 3, "", "2026-01-07", `["Cleo Long","Kit Co"]`, 500)
	finishedOnHC(t, st, 4, "", "2026-01-08", `["Cleo Long"]`, 500)
	finishedOnHC(t, st, 5, "", "2026-01-09", `["Eve One"]`, 900)
	finishedOnHC(t, st, 6, "", "2026-01-10", `["Finn Last"]`, 50)
	finishedOnHC(t, st, 7, "", "2025-01-10", `["Finn Last"]`, 5000) // last year
	// Hardcover knows no author for this one; the library does.
	finishedOnHC(t, st, 8, "", "2026-01-11", `[]`, 10)
	old := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	mustExec(t, st, `INSERT INTO books (id, uuid, title, sort_title, hardcover_id, added_at, updated_at) VALUES (1, 'u1', 'One', 'One', 8, ?1, ?1)`, old)
	mustExec(t, st, `INSERT INTO authors (id, name, sort_name) VALUES (1, 'Cleo Long', 'Long, Cleo')`)
	mustExec(t, st, `INSERT INTO book_authors (book_id, author_id) VALUES (1, 1)`)

	got, err := s.Stats(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	want := []AuthorCount{{"Cleo Long", 3, 1010}, {"A. B. Short", 2, 200}, {"Eve One", 1, 900}, {"Kit Co", 1, 500}}
	if !slices.Equal(got.TopAuthors, want) {
		t.Errorf("top authors = %v, want %v", got.TopAuthors, want)
	}

	// One more book for the second author: a tie on 3, decided by pages.
	finishedOnHC(t, st, 9, "", "2026-02-01", `["A. B. Short"]`, 2000)
	if got, err = s.Stats(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if got.TopAuthors[0] != (AuthorCount{"A. B. Short", 3, 2200}) || got.TopAuthors[1].Name != "Cleo Long" {
		t.Errorf("after the tie: %v, want A. B. Short first with more pages", got.TopAuthors)
	}
}

// Days left run from today to the goal's end date: 0 on the last day and after it.
func TestPaceDaysLeft(t *testing.T) {
	loc := vienna(t)
	for _, c := range []struct {
		end   string
		today time.Time
		want  int
	}{
		{"2027-01-01", time.Date(2026, 12, 19, 0, 0, 0, 0, loc), 13},
		{"2026-10-26", time.Date(2026, 10, 24, 0, 0, 0, 0, loc), 2}, // the clocks go back in between
		{"2026-12-31", time.Date(2026, 12, 31, 0, 0, 0, 0, loc), 0},
		{"2026-12-31", time.Date(2027, 2, 1, 0, 0, 0, 0, loc), 0},
	} {
		if got := PaceOf(Goal{Goal: 40, StartDate: "2026-01-01", EndDate: c.end}, c.today).DaysLeft; got != c.want {
			t.Errorf("until %s on %s: %d days left, want %d", c.end, c.today.Format(time.DateOnly), got, c.want)
		}
	}
}
