package home

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"bookserver/internal/store"
)

// logStep writes one library reading step of book (10 % of its pages) at `at`.
func logStep(t *testing.T, st *store.Store, book int64, at time.Time) {
	t.Helper()
	mustExec(t, st, `INSERT INTO reading_log (source, at, book_id, progress_was, progress) VALUES ('library', ?, ?, 0.1, 0.2)`,
		at.UTC(), book)
}

func dayNames(ds []Day) []string {
	out := []string{}
	for _, d := range ds {
		out = append(out, d.Day)
	}
	return out
}

// A streak counts local (Vienna) days: DST change days are one day each and midnight splits days by local time.
func TestStreakLocalDays(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, loc) }

	cases := []struct {
		name  string
		now   time.Time
		steps []time.Time
		days  []string
		pages []int
	}{
		{
			name: "spring forward 2026-03-29",
			now:  at(2026, 3, 30, 12, 0),
			steps: []time.Time{
				at(2026, 3, 28, 12, 0),
				at(2026, 3, 29, 0, 30),  // Mar 28 in UTC
				at(2026, 3, 29, 23, 30), // CEST
				at(2026, 3, 30, 0, 15),  // Mar 29 in UTC
			},
			days:  []string{"2026-03-28", "2026-03-29", "2026-03-30"},
			pages: []int{10, 20, 10},
		},
		{
			name: "fall back 2026-10-25",
			now:  at(2026, 10, 26, 12, 0),
			steps: []time.Time{
				at(2026, 10, 24, 12, 0),
				at(2026, 10, 25, 0, 30),  // CEST, Oct 24 in UTC
				at(2026, 10, 25, 23, 30), // CET
				at(2026, 10, 26, 0, 15),  // Oct 25 in UTC
			},
			days:  []string{"2026-10-24", "2026-10-25", "2026-10-26"},
			pages: []int{10, 20, 10},
		},
		{
			name: "one minute apart across midnight",
			now:  at(2026, 6, 16, 12, 0),
			steps: []time.Time{
				at(2026, 6, 15, 23, 59), // both Jun 15 in UTC
				at(2026, 6, 16, 0, 0),
			},
			days:  []string{"2026-06-15", "2026-06-16"},
			pages: []int{10, 10},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, st := newService(t, c.now)
			mustExec(t, st, `INSERT INTO books (id, uuid, title, sort_title, page_count, added_at, updated_at) VALUES (1, 'u1', 'One', 'One', 100, ?1, ?1)`,
				c.now.AddDate(-1, 0, 0).UTC())
			for _, a := range c.steps {
				logStep(t, st, 1, a)
			}
			sk, err := s.Streak(ctx, 2)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(dayNames(sk.Days), c.days) {
				t.Fatalf("days = %v, want %v", dayNames(sk.Days), c.days)
			}
			for i, d := range sk.Days {
				if d.Pages != c.pages[i] || d.Books != 1 {
					t.Errorf("%s: %d pages from %d books, want %d from 1", d.Day, d.Pages, d.Books, c.pages[i])
				}
			}
			if sk.Current != len(c.days) || sk.Longest != len(c.days) {
				t.Errorf("current %d longest %d, want %d", sk.Current, sk.Longest, len(c.days))
			}
		})
	}
}

// The current streak runs up to today, or to yesterday while today has no reading yet; a missed day resets it; Longest is the longest run in the period, which starts on a Monday.
func TestStreakRuns(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	at := func(m time.Month, d, h int) time.Time { return time.Date(2026, m, d, h, 0, 0, 0, loc) }
	read := []time.Time{at(5, 31, 12)} // before the period
	for _, d := range []int{5, 6, 7, 8, 9, 11, 14, 15, 16} {
		read = append(read, at(6, d, 12))
	}

	cases := []struct {
		name    string
		now     time.Time
		extra   []time.Time
		current int
		days    int
	}{
		{"today still open", at(6, 17, 8), nil, 3, 9},           // Wednesday
		{"yesterday and today missed", at(6, 18, 8), nil, 0, 9}, // Thursday
		{"read today after a gap", at(6, 18, 8), []time.Time{at(6, 18, 7)}, 1, 10},
		{"read today too", at(6, 17, 22), []time.Time{at(6, 17, 21)}, 4, 10},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, st := newService(t, c.now)
			mustExec(t, st, `INSERT INTO books (id, uuid, title, sort_title, page_count, added_at, updated_at) VALUES (1, 'u1', 'One', 'One', 100, ?1, ?1)`,
				c.now.AddDate(-1, 0, 0).UTC())
			for _, a := range append(append([]time.Time{}, read...), c.extra...) {
				logStep(t, st, 1, a)
			}
			sk, err := s.Streak(ctx, 3)
			if err != nil {
				t.Fatal(err)
			}
			if want := time.Date(2026, 6, 1, 0, 0, 0, 0, loc); !sk.From.Equal(want) {
				t.Errorf("from = %v, want Monday %v", sk.From, want)
			}
			if today := time.Date(c.now.Year(), c.now.Month(), c.now.Day(), 0, 0, 0, 0, loc); !sk.To.Equal(today) {
				t.Errorf("to = %v, want %v", sk.To, today)
			}
			if sk.Current != c.current || sk.Longest != 5 || len(sk.Days) != c.days {
				t.Errorf("current %d longest %d days %v, want %d, 5 and %d days", sk.Current, sk.Longest, dayNames(sk.Days), c.current, c.days)
			}
			if len(sk.Days) > 0 && sk.Days[0].Day != "2026-06-05" {
				t.Errorf("first day %s: a day before the period is listed", sk.Days[0].Day)
			}
		})
	}
}

// Stats: every one of the last N days, pages per day, this year's pages, minutes and books (Hardcover's reads by finish date, plus library reads not on its shelves), 12 months, rating average, Kobo minutes and pace against the current goal.
func TestStats(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, loc) }
	now := at(2026, 6, 15, 12, 0)
	s, st := newService(t, now)
	old := at(2024, 1, 1, 0, 0).UTC()
	mustExec(t, st, `INSERT INTO books (id, uuid, title, sort_title, page_count, hardcover_id, added_at, updated_at) VALUES
		(1, 'u1', 'One', 'One', 100, NULL, ?1, ?1),
		(2, 'u2', 'Two', 'Two', 200, 700, ?1, ?1)`, old)
	addBooksFrom(t, st, 3, 7, old)

	// Reading days.
	mustExec(t, st, `INSERT INTO reading_log (source, at, book_id, progress_was, progress, minutes) VALUES
		('library', ?, 1, 0.0, 0.1, NULL),
		('library', ?, 1, 0.1, 0.3, NULL),
		('library', ?, 1, NULL, NULL, 30),
		('library', ?, 1, 0.3, 0.35, NULL),
		('library', ?, 2, 0.0, 0.5, NULL)`,
		at(2026, 6, 13, 10, 0).UTC(), at(2026, 6, 15, 9, 0).UTC(), at(2026, 6, 14, 20, 0).UTC(),
		at(2025, 12, 31, 23, 30).UTC(), // last year here (22:30 UTC)
		at(2026, 1, 1, 0, 30).UTC())    // this year here (still 2025 in UTC)
	mustExec(t, st, `INSERT INTO reading_log (source, at, day, hc_book_id, pages, hc_journal_id) VALUES ('hardcover', ?, '2026-03-10', 800, 40, 1)`,
		at(2026, 3, 10, 12, 0).UTC())

	// Finished books.
	setState(t, st, 3, "read", nil, tp(at(2026, 2, 10, 12, 0)), 4.0)
	setState(t, st, 4, "read", nil, tp(at(2026, 1, 1, 0, 30)), 3.0)    // 2026 here
	setState(t, st, 5, "read", nil, tp(at(2025, 12, 31, 23, 30)), 1.0) // 2025 here
	setState(t, st, 6, "read", nil, tp(at(2026, 5, 5, 12, 0)), nil)
	setState(t, st, 7, "read", nil, tp(at(2025, 5, 1, 12, 0)), 5.0) // before the 12 months
	// Book 2 is read on Hardcover in April; here it has another date: Hardcover's counts, once.
	setState(t, st, 2, "read", nil, tp(at(2026, 6, 15, 9, 0)), nil)
	mustExec(t, st, `INSERT INTO hc_user_books (hc_book_id, user_book_id, status, rating, finished_at, fetched_at) VALUES
		(800, 1, 'read', 5, ?, ?), (700, 2, 'read', 2, ?, ?), (900, 3, 'read', 4, NULL, ?)`,
		at(2026, 3, 5, 12, 0).UTC(), old, at(2026, 4, 1, 12, 0).UTC(), old, old) // 900: read, no finish date: no year, no month
	// Page counts: the edition read (700), the Hardcover book (800), the library (3, 4); 6 has none.
	mustExec(t, st, `UPDATE hc_user_books SET edition_pages = 250 WHERE hc_book_id = 700`)
	mustExec(t, st, `INSERT INTO hc_books (id, title, pages, fetched_at) VALUES (800, 'x', 400, ?1), (700, 'y', 999, ?1)`, old)
	mustExec(t, st, `UPDATE books SET page_count = 100 WHERE id IN (3, 4)`)
	mustExec(t, st, `INSERT INTO kobo_reading (book_id, status, spent_minutes, last_modified) VALUES (1, 'Reading', 120, ?1), (2, 'Reading', 30, ?1)`, old)
	mustExec(t, st, `INSERT INTO hc_goals (id, metric, goal, progress, start_date, end_date, state, archived, fetched_at) VALUES
		(1, 'book', 24, 10, '2026-01-01', '2026-12-31', 'active', 0, ?1),
		(2, 'page', 10000, 3000, '2026-01-01', '2026-12-31', 'active', 0, ?1),
		(3, 'book', 50, 5, '2026-01-01', '2026-12-31', 'active', 1, ?1)`, old)

	got, err := s.Stats(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Today.Equal(at(2026, 6, 15, 0, 0)) || got.Year != 2026 {
		t.Errorf("today %v year %d", got.Today, got.Year)
	}
	wantDays := []Day{
		{Day: "2026-06-09"}, {Day: "2026-06-10"}, {Day: "2026-06-11"}, {Day: "2026-06-12"},
		{Day: "2026-06-13", Pages: 10, Books: 1}, {Day: "2026-06-14", Minutes: 30, Books: 1}, {Day: "2026-06-15", Pages: 20, Books: 1},
	}
	if !slices.Equal(got.Days, wantDays) {
		t.Errorf("days = %+v\nwant %+v", got.Days, wantDays)
	}
	if math.Abs(got.PagesPerDay-30.0/7) > 1e-9 {
		t.Errorf("pages per day = %v, want 30/7", got.PagesPerDay)
	}
	if got.YearPages != 850 || got.YearMinutes != 30 {
		t.Errorf("year pages %d minutes %d, want 850 (the finished books) and 30", got.YearPages, got.YearMinutes)
	}
	if got.YearBooks != 5 || got.RatingCount != 4 || got.RatingAverage == nil || *got.RatingAverage != 3.5 {
		t.Errorf("year books %d, ratings %d avg %v; want 5 books, 4 ratings averaging 3.5", got.YearBooks, got.RatingCount, got.RatingAverage)
	}
	wantMonths := map[string]int{"2025-12": 1, "2026-01": 1, "2026-02": 1, "2026-03": 1, "2026-04": 1, "2026-05": 1}
	if len(got.Months) != 12 || got.Months[0].Month != "2025-07" || got.Months[11].Month != "2026-06" {
		t.Fatalf("months = %+v", got.Months)
	}
	for _, m := range got.Months {
		if m.Books != wantMonths[m.Month] {
			t.Errorf("%s: %d books, want %d", m.Month, m.Books, wantMonths[m.Month])
		}
	}
	if got.KoboMinutesAll != 150 {
		t.Errorf("kobo minutes = %d, want 150", got.KoboMinutesAll)
	}
	// 166 of 365 days have passed (today counts): 24 * 166/365 = 10.9.
	if got.Pace == nil || got.Pace.Goal.ID != 1 || got.Pace.Expected != 10.9 || got.Pace.Ahead != -0.9 {
		t.Errorf("pace = %+v, want the book goal, expected 10.9, 0.9 behind", got.Pace)
	}
}

func addBooksFrom(t *testing.T, st *store.Store, from, to int, added time.Time) {
	t.Helper()
	for i := from; i <= to; i++ {
		mustExec(t, st, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (?, ?, 'Book', 'Book', ?, ?)`,
			i, "b"+string(rune('a'+i)), added, added)
	}
}

// Goals come current first (not archived, latest end first) with their completion time.
func TestGoalsOrder(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, vienna(t))
	s, st := newService(t, now)
	done := time.Date(2025, 11, 2, 9, 0, 0, 0, time.UTC)
	mustExec(t, st, `INSERT INTO hc_goals (id, metric, goal, progress, start_date, end_date, description, state, archived, completed_at, fetched_at) VALUES
		(3, 'book', 50, 5, '2026-01-01', '2026-12-31', '', 'active', 1, NULL, ?1),
		(4, 'book', 12, 12, '2025-01-01', '2025-12-31', 'Last year', 'completed', 0, ?2, ?1),
		(2, 'page', 10000, 3000, '2026-01-01', '2026-12-31', '', 'active', 0, NULL, ?1),
		(1, 'book', 24, 10, '2026-01-01', '2026-12-31', '', 'active', 0, NULL, ?1)`, now.UTC(), done)
	gs, err := s.Goals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var order []int64
	for _, g := range gs {
		order = append(order, g.ID)
	}
	if !slices.Equal(order, []int64{1, 2, 4, 3}) {
		t.Fatalf("order = %v, want 1, 2, 4, 3", order)
	}
	if gs[2].CompletedAt == nil || !gs[2].CompletedAt.Equal(done) || gs[2].Description != "Last year" || !gs[3].Archived {
		t.Errorf("goal details: %+v / %+v", gs[2], gs[3])
	}
}

// CurrentGoal is the goal running today (start and end days included), never an archived one, preferring a books goal.
func TestCurrentGoal(t *testing.T) {
	today := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	page := Goal{ID: 1, Metric: "page", StartDate: "2026-06-15", EndDate: "2026-06-30"}
	book := Goal{ID: 2, Metric: "book", StartDate: "2026-01-01", EndDate: "2026-06-15"}
	archived := Goal{ID: 3, Metric: "book", StartDate: "2026-01-01", EndDate: "2026-12-31", Archived: true}
	ended := Goal{ID: 4, Metric: "book", StartDate: "2026-01-01", EndDate: "2026-06-14"}
	future := Goal{ID: 5, Metric: "book", StartDate: "2026-06-16", EndDate: "2026-12-31"}
	cases := []struct {
		goals []Goal
		want  int64
	}{
		{[]Goal{page, book}, 2},
		{[]Goal{page, archived, ended, future}, 1},
		{[]Goal{archived, ended, future}, 0},
		{nil, 0},
	}
	for i, c := range cases {
		g := CurrentGoal(c.goals, today)
		var got int64
		if g != nil {
			got = g.ID
		}
		if got != c.want {
			t.Errorf("case %d: goal %d, want %d", i, got, c.want)
		}
	}
}

// PaceOf: an even pace from the start to the end date with today counted as passed, clamped before the start and after the end; broken dates give no pace.
func TestPaceEdges(t *testing.T) {
	g := Goal{Goal: 365, Progress: 100, StartDate: "2026-01-01", EndDate: "2026-12-31"}
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	cases := []struct {
		name            string
		g               Goal
		today           time.Time
		expected, ahead float64
	}{
		{"first day", g, day(2026, 1, 1), 1, 99},
		{"last day", g, day(2026, 12, 31), 365, -265},
		{"after the end", g, day(2027, 3, 1), 365, -265},
		{"before the start", g, day(2025, 12, 1), 0, 100},
		{"bad date", Goal{Goal: 10, Progress: 3, StartDate: "soon", EndDate: "2026-12-31"}, day(2026, 6, 1), 0, 0},
		{"end before start", Goal{Goal: 10, Progress: 3, StartDate: "2026-12-31", EndDate: "2026-01-01"}, day(2026, 6, 1), 0, 0},
	}
	for _, c := range cases {
		p := PaceOf(c.g, c.today)
		if p.Expected != c.expected || p.Ahead != c.ahead || p.Goal != c.g {
			t.Errorf("%s: expected %v ahead %v, want %v and %v", c.name, p.Expected, p.Ahead, c.expected, c.ahead)
		}
	}
}
