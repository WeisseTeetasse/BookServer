package home

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/store"
)

// shelfBook is a book on the Hardcover shelves for the Stats pages' tests.
type shelfBook struct {
	id                      int64
	status, started, finish string // status "" = read
	pages                   int
	rating                  float64
	authors                 []string
	genres, moods           []string
	audio                   bool
}

func shelve(t *testing.T, st *store.Store, books ...shelfBook) {
	t.Helper()
	null := func(s string) any {
		if s == "" {
			return nil
		}
		return parseDay(s)
	}
	list := func(l []string) string {
		b, _ := json.Marshal(append([]string{}, l...))
		return string(b)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, b := range books {
		if b.status == "" {
			b.status = "read"
		}
		if b.authors == nil {
			b.authors = []string{"Ada Example"}
		}
		var rating any
		if b.rating > 0 {
			rating = b.rating
		}
		mustExec(t, st, `INSERT INTO hc_books (id, title, authors, pages, genres, moods, fetched_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			b.id, fmt.Sprintf("Book %d", b.id), list(b.authors), b.pages, list(b.genres), list(b.moods), now)
		mustExec(t, st, `INSERT INTO hc_user_books (hc_book_id, user_book_id, status, rating, started_at, finished_at, audio, fetched_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			b.id, b.id, b.status, rating, null(b.started), null(b.finish), b.audio, now)
	}
}

// logPages writes a day's pages of a Hardcover book, as its journal has them.
func logPages(t *testing.T, st *store.Store, hc int64, day string, pages int) {
	t.Helper()
	mustExec(t, st, `INSERT INTO reading_log (source, at, day, hc_book_id, pages) VALUES ('hardcover', ?, ?, ?, ?)`, parseDay(day), day, hc, pages)
}

// logKobo writes a day's reading of a library book on the Kobo.
func logKobo(t *testing.T, st *store.Store, book int64, day string, was, progress float64, minutes int) {
	t.Helper()
	mustExec(t, st, `INSERT INTO reading_log (source, at, book_id, progress_was, progress, minutes) VALUES ('library', ?, ?, ?, ?, ?)`,
		parseDay(day).Add(10*time.Hour), book, was, progress, minutes)
}

// logEveryDay logs a book on every day from `from` to `to`, so that the daily logging counts as steady.
func logEveryDay(t *testing.T, st *store.Store, hc int64, from, to string, pages int) {
	t.Helper()
	for d := from; d <= to; d = addDays(d, 1) {
		logPages(t, st, hc, d, pages)
	}
}

func statsService(t *testing.T, today string) (*Service, *store.Store) {
	t.Helper()
	d := parseDay(today)
	return newService(t, time.Date(d.Year(), d.Month(), d.Day(), 12, 0, 0, 0, vienna(t)))
}

func listenedOf(t *testing.T, s *Service) map[string]string {
	t.Helper()
	l, err := s.library(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for k, b := range l.books {
		if b.ListenedBy != "" {
			out[k] = fmt.Sprint(b.Listened, " ", b.ListenedBy)
		}
	}
	return out
}

func keysOf(books []*Read) string {
	var out []string
	for _, b := range books {
		out = append(out, b.Key)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func equal[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func TestSteadySince(t *testing.T) {
	log := func(days ...string) map[dayKey]daySum {
		out := map[dayKey]daySum{}
		for _, d := range days {
			out[dayKey{"1", d}] = daySum{pages: 1}
		}
		return out
	}
	run := func(from string, n, step int) (out []string) {
		for i := range n {
			out = append(out, addDays(from, i*step))
		}
		return out
	}
	equal(t, "nothing logged", steadySince(log()), "")
	equal(t, "29 days", steadySince(log(run("2026-03-01", 29, 1)...)), "")
	equal(t, "30 days in a row", steadySince(log(run("2026-03-01", 30, 1)...)), "2026-03-01")
	equal(t, "every second day", steadySince(log(run("2026-03-01", 30, 2)...)), "2026-03-01")
	equal(t, "every third day", steadySince(log(run("2026-03-01", 60, 3)...)), "")
	equal(t, "old single entries", steadySince(log(append(run("2024-01-01", 5, 40), run("2026-03-01", 40, 1)...)...)), "2026-03-01")
}

// Which books were listened to: what the owner said, then the edition on Hardcover, then hardly any logged pages.
func TestListened(t *testing.T) {
	s, st := statsService(t, "2026-06-30")
	shelve(t, st,
		shelfBook{id: 1, status: "reading", started: "2026-03-01", pages: 9000}, // makes the logging steady
		shelfBook{id: 2, started: "2026-05-01", finish: "2026-05-05", pages: 300},
		shelfBook{id: 3, started: "2026-05-01", finish: "2026-05-05", pages: 300},
		shelfBook{id: 4, started: "2026-05-01", finish: "2026-05-05", pages: 300},
		shelfBook{id: 5, started: "2026-02-20", finish: "2026-03-05", pages: 300}, // begun before the logging
		shelfBook{id: 6, started: "2025-05-01", finish: "2025-05-05", pages: 300, audio: true},
		shelfBook{id: 7, status: "dnf", started: "2026-05-01", pages: 300},
		shelfBook{id: 8, finish: "2026-05-05", pages: 0}, // no page count, no start
	)
	logEveryDay(t, st, 1, "2026-03-01", "2026-06-30", 10)
	logPages(t, st, 3, "2026-05-02", 29) // under a tenth: looked into
	logPages(t, st, 4, "2026-05-02", 30)
	want := map[string]string{"hc2": "true guess", "hc3": "true guess", "hc6": "true hardcover", "hc8": "true guess"}
	if got := listenedOf(t, s); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("listened = %v\nwant %v", got, want)
	}

	// Kobo minutes are reading too.
	addBooks(t, st, 1, parseDay("2026-01-01"))
	mustExec(t, st, `UPDATE books SET hardcover_id = 2, page_count = 300 WHERE id = 1`)
	logKobo(t, st, 1, "2026-05-02", 0, 0, 14)
	equal(t, "14 minutes", listenedOf(t, s)["1"], "true guess")
	logKobo(t, st, 1, "2026-05-03", 0, 0, 1)
	equal(t, "15 minutes", listenedOf(t, s)["1"], "")

	// The owner's word wins, both ways, by either id.
	ctx := context.Background()
	for _, x := range []struct {
		book, hc int64
		listened bool
	}{{0, 3, false}, {0, 6, false}, {1, 0, true}, {0, 4, true}} {
		if err := s.SetListened(ctx, x.book, x.hc, x.listened); err != nil {
			t.Fatal(err)
		}
	}
	want = map[string]string{"1": "true owner", "hc3": "false owner", "hc4": "true owner", "hc6": "false owner", "hc8": "true guess"}
	if got := listenedOf(t, s); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("after the owner's word: %v\nwant %v", got, want)
	}
	// Said again: the newest counts, and there is one row per book.
	if err := s.SetListened(ctx, 0, 2, false); err != nil {
		t.Fatal(err)
	}
	equal(t, "said again by the other id", listenedOf(t, s)["1"], "false owner")
	var n int
	if err := st.R.QueryRow(`SELECT count(*) FROM listened_books WHERE book_id = 1 OR hc_book_id = 2`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d rows for the book (%v), want 1", n, err)
	}
	// It stays when the library book is deleted.
	mustExec(t, st, `DELETE FROM books WHERE id = 1`)
	equal(t, "library book deleted", listenedOf(t, s)["hc2"], "false owner")

	for _, x := range [][2]int64{{99, 0}, {0, 99}} {
		if err := s.SetListened(ctx, x[0], x[1], true); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("unknown book %v: %v", x, err)
		}
	}
}

// Without steady logging nothing is guessed: every book would look listened to.
func TestListenedNeedsSteadyLogging(t *testing.T) {
	s, st := statsService(t, "2026-06-30")
	shelve(t, st, shelfBook{id: 2, started: "2026-05-01", finish: "2026-05-05", pages: 300})
	logPages(t, st, 2, "2026-05-02", 3)
	if got := listenedOf(t, s); len(got) != 0 {
		t.Errorf("listened = %v, want none", got)
	}
}

// The pages of books listened to count nowhere: not on the days, not in the Stats widget.
func TestListenedPagesDoNotCount(t *testing.T) {
	s, st := statsService(t, "2026-05-10")
	ctx := context.Background()
	shelve(t, st, shelfBook{id: 1, started: "2026-05-01", finish: "2026-05-08", pages: 400}, shelfBook{id: 2, started: "2026-05-01", finish: "2026-05-08", pages: 100})
	logPages(t, st, 1, "2026-05-05", 200)
	logPages(t, st, 1, "2026-05-06", 200)
	logPages(t, st, 2, "2026-05-05", 100)
	pages := func() (month, widget, year int) {
		t.Helper()
		m, err := s.StatsMonth(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		w, err := s.Stats(ctx, 7)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range w.Days {
			widget += d.Pages
		}
		return m.Sum.Pages, widget, w.YearPages
	}
	m, w, y := pages()
	if m != 500 || w != 500 || y != 500 {
		t.Fatalf("read: month %d, widget %d, year %d; want 500 each", m, w, y)
	}
	if err := s.SetListened(ctx, 0, 1, true); err != nil {
		t.Fatal(err)
	}
	// It still counts as a book: in the goal, in the month and in the Stats widget.
	mustExec(t, st, `INSERT INTO hc_goals (id, metric, goal, progress, start_date, end_date, state, archived, fetched_at) VALUES (1, 'book', 40, 2, '2026-01-01', '2026-12-31', 'active', 0, ?)`, parseDay("2026-01-01"))
	if g, err := s.StatsGoal(ctx, nil); err != nil || g.Goal != 40 || len(g.Finished) != 2 {
		t.Errorf("goal: %v, %d of %d books; want 2 of 40", err, len(g.Finished), g.Goal)
	}
	if g, err := s.StatsMonth(ctx, ""); err != nil || g.Months[4].Books != 2 || g.Goal == nil || g.Goal.Books != 2 {
		t.Errorf("month: %v, %+v, goal %+v; want 2 books", err, g.Months[4], g.Goal)
	}
	if v, err := s.Stats(ctx, 7); err != nil || v.YearBooks != 2 || v.Months[11].Books != 2 {
		t.Errorf("widget: %v, %d books in the year, %+v this month; want 2", err, v.YearBooks, v.Months[11])
	}
	m, w, y = pages()
	if m != 100 || w != 100 || y != 100 {
		t.Errorf("listened: month %d, widget %d, year %d; want 100 each", m, w, y)
	}
	got, err := s.StatsMonth(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "books", got.Sum.Books, 2)
	equal(t, "listened", got.Sum.Listened, 1)
	equal(t, "reading days", got.Sum.ReadingDays, 1)
	// On the calendar only on its first and last day.
	for _, d := range got.Days {
		has := slices.ContainsFunc(d.Books, func(b DayBook) bool { return b.Key == "hc1" })
		if want := d.Day == "2026-05-01" || d.Day == "2026-05-08"; has != want {
			t.Errorf("%s: listened book shown %v, want %v", d.Day, has, want)
		}
	}
}

// Before the daily logging a finished book's pages are spread over its days.
func TestEstimatedPages(t *testing.T) {
	s, st := statsService(t, "2026-06-30")
	shelve(t, st,
		shelfBook{id: 1, status: "reading", started: "2026-05-01", pages: 9000},
		shelfBook{id: 2, started: "2025-05-01", finish: "2025-05-10", pages: 300},
		shelfBook{id: 3, finish: "2025-07-14", pages: 140},                        // no start: two weeks
		shelfBook{id: 4, started: "2025-08-01", finish: "2025-08-10", pages: 100}, // more than half logged
		shelfBook{id: 5, started: "2026-04-21", finish: "2026-05-10", pages: 200}, // into the logging: only the days before
		shelfBook{id: 6, started: "2025-09-10", finish: "2025-09-01", pages: 200}, // dates the wrong way round
		shelfBook{id: 7, started: "2025-10-01", finish: "2025-10-02", pages: 200, audio: true},
		shelfBook{id: 8, started: "2025-11-01", finish: "2025-11-10", pages: 100}, // a little logged
	)
	logEveryDay(t, st, 1, "2026-05-01", "2026-06-30", 10)
	logPages(t, st, 4, "2025-08-03", 60)
	logPages(t, st, 5, "2026-05-02", 40)
	logPages(t, st, 8, "2025-11-05", 10)
	l, err := s.library(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "since", l.since, "2026-05-01")
	for _, x := range []struct {
		from, to            string
		pages, est, reading int
	}{
		{"2025-05-01", "2025-05-31", 0, 300, 0},
		{"2025-07-01", "2025-07-31", 0, 140, 0},
		{"2025-08-01", "2025-08-31", 60, 0, 1},
		{"2025-09-01", "2025-09-30", 0, 0, 0},
		{"2025-10-01", "2025-10-31", 0, 0, 0},
		{"2025-11-01", "2025-11-30", 10, 90, 1},
	} {
		days, sum := l.period(x.from, x.to)
		if sum.Pages != x.pages || sum.EstimatedPages != x.est || sum.ReadingDays != x.reading {
			t.Errorf("%s: %+v, want %d pages, %d estimated, %d days", x.from, sum, x.pages, x.est, x.reading)
		}
		if want := daysBetween(x.from, x.to) + 1; len(days) != want {
			t.Errorf("%s: %d days, want %d", x.from, len(days), want)
		}
	}
	for d := range l.estimated {
		if d >= l.since {
			t.Errorf("estimated pages on %s, after the logging began", d)
		}
	}
}

func TestStatsMonth(t *testing.T) {
	s, st := statsService(t, "2026-05-20")
	ctx := context.Background()
	addBooks(t, st, 2, parseDay("2026-01-01"))
	shelve(t, st,
		shelfBook{id: 10, started: "2026-04-20", finish: "2026-05-05", pages: 400, rating: 4},
		shelfBook{id: 11, started: "2026-05-05", finish: "2026-05-05", pages: 120, rating: 4},
		shelfBook{id: 12, started: "2026-05-06", status: "reading", pages: 300},
		shelfBook{id: 13, started: "2026-05-06", status: "want", pages: 300}, // a start left over from before
		shelfBook{id: 14, finish: "2026-04-02", pages: 200},
		shelfBook{id: 15, finish: "2025-12-31", pages: 200},
	)
	mustExec(t, st, `UPDATE books SET hardcover_id = 12, page_count = 300 WHERE id = 1`)
	mustExec(t, st, `UPDATE books SET page_count = 100 WHERE id = 2`)
	mustExec(t, st, `INSERT INTO hc_goals (id, metric, goal, progress, start_date, end_date, state, archived, fetched_at) VALUES (1, 'book', 40, 3, '2025-12-31', '2026-12-30', 'active', 0, ?)`, parseDay("2026-01-01"))
	logPages(t, st, 10, "2026-05-01", 50)
	logPages(t, st, 10, "2026-05-05", 80)
	logPages(t, st, 11, "2026-05-05", 120)
	logKobo(t, st, 1, "2026-05-07", 0, 0.1, 40)
	logKobo(t, st, 2, "2026-05-07", 0, 0, 4) // a glance next to another book
	logKobo(t, st, 2, "2026-05-08", 0, 0, 3) // the only one that day
	logPages(t, st, 14, "2026-04-02", 200)

	m, err := s.StatsMonth(ctx, "2026-05")
	if err != nil {
		t.Fatal(err)
	}
	if want := (Sum{Pages: 280, Minutes: 47, ReadingDays: 4, Books: 2}); m.Sum.Pages != want.Pages || m.Sum.Minutes != want.Minutes || m.Sum.ReadingDays != want.ReadingDays || m.Sum.Books != want.Books {
		t.Errorf("sum = %+v, want %+v", m.Sum, want)
	}
	equal(t, "days", len(m.Days), 31)
	equal(t, "days so far", m.DaysSoFar, 20)
	equal(t, "first", m.First, "2025-12")
	equal(t, "last", m.Last, "2026-05")
	equal(t, "finished", strings.Join(m.Finished, " "), "hc10 hc11")
	equal(t, "book of the month", m.BookOfMonth, "hc10") // same stars, longer
	if m.BestDay == nil || m.BestDay.Day != "2026-05-05" || m.BestDay.Pages != 200 {
		t.Errorf("best day = %+v", m.BestDay)
	}
	if m.RatingAverage == nil || *m.RatingAverage != 4 {
		t.Errorf("rating = %v", m.RatingAverage)
	}
	if m.Before == nil || m.Before.Pages != 200 || m.Before.Books != 1 {
		t.Errorf("the month before = %+v", m.Before)
	}
	if m.Goal == nil || *m.Goal != (GoalThen{Goal: 40, Books: 3}) {
		t.Errorf("goal = %+v, want 3 of 40", m.Goal)
	}
	equal(t, "months", len(m.Months), 12)
	equal(t, "April", m.Months[3], MonthBooks{"2026-04", 1})
	day := func(n int) string {
		var out []string
		for _, b := range m.Days[n-1].Books {
			x := b.Key
			if b.Started {
				x += "+"
			}
			if b.Finished {
				x += "!"
			}
			out = append(out, x)
		}
		return strings.Join(out, " ")
	}
	for n, want := range map[int]string{1: "hc10", 2: "", 5: "hc11+! hc10!", 6: "1+", 7: "1", 8: "2"} {
		equal(t, fmt.Sprintf("May %d", n), day(n), want)
	}
	equal(t, "books", keysOf(m.Books), "1 2 hc10 hc11")

	// Nothing finished: the book most was read of.
	mustExec(t, st, `DELETE FROM hc_user_books WHERE hc_book_id IN (10, 11)`)
	if m, err = s.StatsMonth(ctx, "2026-05"); err != nil {
		t.Fatal(err)
	}
	equal(t, "book of a month without finishes", m.BookOfMonth, "1")

	for _, bad := range []string{"2026-06", "2026-13", "2026", "x", "1899-12", "2026-05-01"} {
		if _, err := s.StatsMonth(ctx, bad); !errors.Is(err, ErrBadPeriod) {
			t.Errorf("%q: %v, want ErrBadPeriod", bad, err)
		}
	}
}

func TestStatsYearAndYears(t *testing.T) {
	s, st := statsService(t, "2026-05-20")
	ctx := context.Background()
	two := []string{"Ada Example", "Ben Example"}
	shelve(t, st,
		shelfBook{id: 1, started: "2023-12-30", finish: "2023-12-31", pages: 500, rating: 5},
		shelfBook{id: 2, started: "2026-01-01", finish: "2026-01-03", pages: 300, rating: 3, authors: two},
		shelfBook{id: 3, started: "2026-02-01", finish: "2026-02-03", pages: 900, audio: true, authors: two[1:]},
		shelfBook{id: 4, pages: 100}, // read, no date
	)
	logPages(t, st, 2, "2026-01-02", 300)
	y, err := s.StatsYear(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "year", y.Year, 2026)
	equal(t, "years", fmt.Sprint(y.Years), "[2026 2023]")
	equal(t, "days", len(y.Days), 365)
	equal(t, "months", len(y.Months), 12)
	equal(t, "January", y.Months[0].Pages, 300)
	if y.Months[0].BestDay == nil || y.Months[1].BestDay != nil {
		t.Errorf("best days = %+v %+v", y.Months[0].BestDay, y.Months[1].BestDay)
	}
	equal(t, "sum", y.Sum, Sum{Pages: 300, ReadingDays: 1, Books: 2, Listened: 1})
	equal(t, "finished", strings.Join(y.Finished, " "), "hc2 hc3")
	if y, err = s.StatsYear(ctx, ptr(2024)); err != nil || len(y.Days) != 366 || y.Sum != (Sum{}) {
		t.Errorf("a leap year without reading: %v, %d days, %+v", err, len(y.Days), y.Sum)
	}
	for _, bad := range []int{0, 1899, 2027, -1} {
		if _, err := s.StatsYear(ctx, &bad); !errors.Is(err, ErrBadPeriod) {
			t.Errorf("%d: %v, want ErrBadPeriod", bad, err)
		}
	}

	all, err := s.StatsYears(ctx)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "undated", all.Undated, 1)
	equal(t, "pages", all.Pages, 800)
	var got []string
	for _, x := range all.Years {
		author := ""
		if x.TopAuthor != nil {
			author = fmt.Sprintf(" %s %d", x.TopAuthor.Name, len(x.TopAuthor.Finished))
		}
		got = append(got, fmt.Sprintf("%d: %d books %d pages %s%s", x.Year, len(x.Finished), x.Pages, x.Longest, author))
	}
	want := []string{"2023: 1 books 500 pages hc1 Ada Example 1", "2024: 0 books 0 pages ", "2025: 0 books 0 pages ", "2026: 2 books 300 pages hc2 Ben Example 2"}
	if !slices.Equal(got, want) {
		t.Errorf("years = %q\nwant %q", got, want)
	}
}

func TestStatsHabits(t *testing.T) {
	s, st := statsService(t, "2026-05-20") // a Wednesday
	ctx := context.Background()
	addBooks(t, st, 2, parseDay("2026-01-01"))
	mustExec(t, st, `UPDATE books SET page_count = 200`)
	// Book 1: 150 pages in 3 hours. Book 2: too little time for a speed.
	logKobo(t, st, 1, "2026-05-11", 0, 0.5, 120) // Monday
	logKobo(t, st, 1, "2026-05-12", 0.5, 0.75, 60)
	logKobo(t, st, 2, "2026-05-13", 0, 0.9, 30)
	logKobo(t, st, 2, "2026-05-18", 0.9, 0.95, 30) // Monday
	logKobo(t, st, 2, "2026-05-19", 0.95, 1, 0)
	h, err := s.StatsHabits(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "current streak (today still open)", h.CurrentStreak, 2)
	equal(t, "longest streak", h.LongestStreak, 3)
	equal(t, "reading days", h.ReadingDays, 5)
	equal(t, "minutes since", h.MinutesSince, "2026-05-11")
	equal(t, "weekdays", fmt.Sprint(h.Weekdays), "[75 30 15 0 0 0 0]")
	equal(t, "days up to today", len(h.Days), 140)
	equal(t, "speeds", fmt.Sprint(h.Speeds), "[{1 50}]")
	equal(t, "speed", h.PagesPerHour, 50)
	if h.Sittings != nil {
		t.Errorf("sittings without an upload: %+v", h.Sittings)
	}

	// Reading times, over midnight and through the hour the clocks go back.
	loc := vienna(t)
	sit := func(at time.Time, minutes int) {
		mustExec(t, st, `INSERT INTO kobo_sessions (volume, started_at, ended_at) VALUES ('v', ?, ?)`, at.Unix(), at.Add(time.Duration(minutes)*time.Minute).Unix())
	}
	sit(time.Date(2026, 5, 11, 22, 30, 0, 0, loc), 120)
	sit(time.Date(2026, 5, 12, 12, 0, 0, 0, loc), 30)
	sit(time.Date(2025, 10, 26, 1, 30, 0, 0, loc), 120) // 2:00 to 3:00 comes twice
	if h, err = s.StatsHabits(ctx, nil); err != nil {
		t.Fatal(err)
	}
	x := h.Sittings
	if x == nil || x.Count != 2 || x.From != "2026-05-11" || x.To != "2026-05-12" || x.LongestMinutes != 120 || x.LongestDay != "2026-05-11" {
		t.Fatalf("sittings = %+v", x)
	}
	if x.Hours[22] != 30 || x.Hours[23] != 60 || x.Hours[0] != 30 || x.Hours[12] != 30 || x.BestFrom != 22 || x.BestShare != 0.8 {
		t.Errorf("hours = %v, best from %d with %v", x.Hours, x.BestFrom, x.BestShare)
	}
	all, err := s.StatsHabits(ctx, ptr(0))
	if err != nil {
		t.Fatal(err)
	}
	if all.Sittings == nil || all.Sittings.Count != 3 || all.Sittings.From != "2025-10-26" {
		// Also the times from before the first day a book is known of.
		t.Errorf("all years: %+v", all.Sittings)
	}
	equal(t, "by year", fmt.Sprint(all.ByYear), "[{2026 5 350 240}]")
	equal(t, "days of all years", len(all.Days), 0)
	if h, err = s.StatsHabits(ctx, ptr(2025)); err != nil || h.Sittings == nil || h.Sittings.Hours[1] != 30 || h.Sittings.Hours[2] != 90 {
		t.Errorf("the night the clocks go back: %v %+v", err, h.Sittings)
	}
}

func TestStatsBooks(t *testing.T) {
	s, st := statsService(t, "2026-05-20")
	ctx := context.Background()
	shelve(t, st,
		shelfBook{id: 1, started: "2026-01-01", finish: "2026-01-10", pages: 600, rating: 4},
		shelfBook{id: 2, started: "2026-02-01", finish: "2026-02-01", pages: 250, rating: 4.5}, // one day, but short
		shelfBook{id: 3, started: "2026-03-01", finish: "2026-03-30", pages: 1500, audio: true},
		shelfBook{id: 4, finish: "2026-04-01", pages: 100},
		shelfBook{id: 5, started: "2025-01-01", finish: "2025-01-05", pages: 1000},
		shelfBook{id: 6, started: "2026-04-01", finish: "2026-04-02", pages: 1}, // 1 page: unknown on Hardcover
	)
	b, err := s.StatsBooks(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "finished", strings.Join(b.Finished, " "), "hc1 hc2 hc3 hc6")
	equal(t, "without a start", b.NoDates, 1)
	equal(t, "average", b.AverageDays, 10.8) // 10, 1, 30, 2
	equal(t, "median", b.MedianDays, 2)
	equal(t, "records", fmt.Sprint(b.Records), "[{longest hc1 600} {shortest hc4 100} {fastest hc1 60} {slowest hc3 30} {bestRated hc2 4.5}]")
	equal(t, "by year", fmt.Sprint(b.ByYear), "[{2025 1 5} {2026 4 10.8}]")
	equal(t, "books", keysOf(b.Books), "hc1 hc2 hc3 hc4 hc6")
	if b, err = s.StatsBooks(ctx, ptr(0)); err != nil {
		t.Fatal(err)
	}
	equal(t, "longest of all years", fmt.Sprint(b.Records[0]), "{longest hc5 1000}")
}

func TestStatsTaste(t *testing.T) {
	s, st := statsService(t, "2026-05-20")
	ctx := context.Background()
	addBooks(t, st, 1, parseDay("2025-01-01"))
	shelve(t, st,
		shelfBook{id: 1, finish: "2026-01-10", pages: 100, rating: 4, genres: []string{"Fiction", "Fantasy", "War", "Magic", "Dragons", "Fifth"}, moods: []string{"Dark", "Tense", "Sad", "Fourth"}},
		shelfBook{id: 2, finish: "2026-02-10", pages: 100, rating: 3, genres: []string{"Fantasy"}, moods: []string{"Dark"}},
		shelfBook{id: 3, finish: "2026-03-10", pages: 100}, // Hardcover has no tags for it
		shelfBook{id: 4, finish: "2025-03-10", pages: 100, rating: 1, genres: []string{"Horror"}},
	)
	mustExec(t, st, `UPDATE books SET hardcover_id = 1 WHERE id = 1`)
	mark := func(id int, at, kind string, deleted any) {
		mustExec(t, st, `INSERT INTO annotations (kobo_id, kobo_json, kobo_modified_at, book_id, kind, text, created_at, updated_at, deleted_at) VALUES (?, '{}', '', 1, ?, ?, ?, ?, ?)`, fmt.Sprint("k", id), kind, fmt.Sprint("x", id), parseDay(at), parseDay(at), deleted)
	}
	mark(1, "2026-01-05", "highlight", nil)
	mark(2, "2026-01-06", "note", nil)
	mark(3, "2026-01-06", "bookmark", nil)
	mark(4, "2026-01-06", "highlight", parseDay("2026-01-07"))
	mark(5, "2025-01-06", "highlight", nil)
	g, err := s.StatsTaste(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "rated", strings.Join(g.Rated, " "), "1 hc2")
	equal(t, "rating", *g.RatingAverage, 3.5)
	equal(t, "with genres", g.WithGenres, 2)
	equal(t, "genres", fmt.Sprint(g.Genres), "[{Fantasy 2 1 0.667} {Dragons 1 0.5 0.333} {Magic 1 0.5 0.333} {War 1 0.5 0.333}]")
	equal(t, "moods", fmt.Sprint(g.Moods), "[{Dark 2} {Sad 1} {Tense 1}]")
	equal(t, "highlighted", fmt.Sprint(g.Highlighted), "[{1 2}]")
	if len(g.Authors) != 1 || len(g.Authors[0].Finished) != 3 || g.Authors[0].Pages != 300 {
		t.Errorf("authors = %+v", g.Authors)
	}
	equal(t, "books", keysOf(g.Books), "1 hc2 hc3")
	if g, err = s.StatsTaste(ctx, ptr(0)); err != nil {
		t.Fatal(err)
	}
	equal(t, "highlighted in all years", fmt.Sprint(g.Highlighted), "[{1 3}]")
}

func TestStatsGoal(t *testing.T) {
	s, st := statsService(t, "2026-12-30")
	ctx := context.Background()
	addBooks(t, st, 2, parseDay("2026-01-01"))
	mustExec(t, st, `UPDATE books SET page_count = 300`)
	goal := func(id, n int, from, to string, archived int) {
		mustExec(t, st, `INSERT INTO hc_goals (id, metric, goal, progress, start_date, end_date, state, archived, fetched_at) VALUES (?, 'book', ?, 0, ?, ?, 'active', ?, ?)`, id, n, from, to, archived, parseDay("2026-01-01"))
	}
	goal(1, 4, "2025-12-31", "2026-12-30", 0) // a day off, as Hardcover sends them
	goal(2, 2, "2025-01-01", "2025-12-31", 0)
	goal(3, 9, "2026-06-01", "2026-06-30", 0) // a month's
	shelve(t, st,
		shelfBook{id: 1, finish: "2026-01-10", pages: 100}, shelfBook{id: 2, finish: "2026-02-10", pages: 100}, shelfBook{id: 3, finish: "2026-03-10", pages: 100},
		shelfBook{id: 4, finish: "2025-03-10", pages: 100})
	setState(t, st, 1, "reading", tp(parseDay("2026-12-01")), nil, nil)
	mustExec(t, st, `UPDATE reading_states SET progress = 0.9 WHERE book_id = 1`)
	for d := "2026-12-01"; d <= "2026-12-30"; d = addDays(d, 1) {
		logKobo(t, st, 1, d, 0, 0.03, 60)
	}
	g, err := s.StatsGoal(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "goal", g.Goal, 4)
	equal(t, "finished", len(g.Finished), 3)
	equal(t, "expected", g.Expected, 4) // 364 of 365 days
	equal(t, "ahead", g.Ahead, -1)
	equal(t, "days left", g.DaysLeft, 1)
	equal(t, "minutes a day", g.MinutesPerDay, 60)
	if g.Next == nil || g.Next.Key != "1" || g.Next.PagesLeft != 30 || g.Next.MinutesLeft <= 0 {
		t.Fatalf("next = %+v, want book 1 with 30 pages left", g.Next)
	}
	want := 3
	if g.Next.MinutesLeft <= 120 { // today and tomorrow at an hour each
		want = 4
	}
	equal(t, "forecast", g.Forecast, want)
	equal(t, "goals", fmt.Sprint(g.Goals), "[{2026 4 3} {2025 2 1}]")

	if g, err = s.StatsGoal(ctx, ptr(2025)); err != nil {
		t.Fatal(err)
	}
	if g.Goal != 2 || g.DaysLeft != 0 || g.Expected != 2 || g.Forecast != 1 || g.Next != nil {
		t.Errorf("a year that is over: %+v", g)
	}
	if g, err = s.StatsGoal(ctx, ptr(2024)); err != nil || g.Goal != 0 || g.Expected != 0 {
		t.Errorf("a year without a goal: %v %+v", err, g)
	}
	if _, err := s.StatsGoal(ctx, ptr(0)); !errors.Is(err, ErrBadPeriod) {
		t.Errorf("all years: %v, want ErrBadPeriod", err)
	}
}

// An empty library has pages too, and no list is null in the answer.
func TestStatsPagesEmpty(t *testing.T) {
	s, _ := statsService(t, "2026-01-01")
	ctx := context.Background()
	for name, get := range map[string]func() (any, error){
		"month":      func() (any, error) { return s.StatsMonth(ctx, "") },
		"year":       func() (any, error) { return s.StatsYear(ctx, nil) },
		"years":      func() (any, error) { return s.StatsYears(ctx) },
		"habits":     func() (any, error) { return s.StatsHabits(ctx, nil) },
		"all habits": func() (any, error) { return s.StatsHabits(ctx, ptr(0)) },
		"books":      func() (any, error) { return s.StatsBooks(ctx, ptr(0)) },
		"taste":      func() (any, error) { return s.StatsTaste(ctx, ptr(0)) },
		"goal":       func() (any, error) { return s.StatsGoal(ctx, nil) },
	} {
		got, err := get()
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		b, err := json.Marshal(got)
		if err != nil || strings.Contains(string(b), "null") {
			t.Errorf("%s: %v %s", name, err, b)
		}
	}
}

// The book page: a book listened to has no pages a day.
func TestBookStatsListened(t *testing.T) {
	s, st := statsService(t, "2026-05-20")
	ctx := context.Background()
	addBook(t, s, 1, 300, 501)
	addBook(t, s, 2, 300, 501) // another copy
	shelve(t, st, shelfBook{id: 501, started: "2026-05-01", finish: "2026-05-10", pages: 300})
	setState(t, st, 1, "read", tp(parseDay("2026-05-01")), tp(parseDay("2026-05-10")), nil)
	setState(t, st, 2, "read", tp(parseDay("2026-05-01")), tp(parseDay("2026-05-10")), nil)
	for _, want := range []bool{true, false} {
		if err := s.SetListened(ctx, 1, 0, want); err != nil {
			t.Fatal(err)
		}
		for _, id := range []int64{1, 2} {
			b, err := s.BookStats(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if b.Listened == nil || *b.Listened != want || (b.PagesPerDay > 0) == want {
				t.Errorf("copy %d, listened %v: %v, %v pages a day", id, want, b.Listened, b.PagesPerDay)
			}
		}
	}
	mustExec(t, st, `UPDATE reading_states SET status = 'reading', finished_at = NULL WHERE book_id = 1`)
	if b, err := s.BookStats(ctx, 1); err != nil || b.Listened != nil {
		t.Errorf("a book being read: %v %v, want no answer", err, b.Listened)
	}
}

// Times of day from the syncs: each report ends when the book was last read.
func TestSpans(t *testing.T) {
	s, st := statsService(t, "2026-05-20")
	loc := vienna(t)
	addBooks(t, st, 1, parseDay("2026-01-01"))
	at := func(day, h, m, sec int) time.Time { return time.Date(2026, 5, day, h, m, sec, 0, loc) }
	report := func(end time.Time, minutes int) {
		mustExec(t, st, `INSERT INTO reading_log (source, at, book_id, minutes) VALUES ('library', ?, 1, ?)`, end.UTC(), minutes)
	}
	list := func(from, to time.Time) string {
		t.Helper()
		got, err := s.spans(context.Background(), loc)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, x := range overlapping(got, span{from: from.Unix(), to: to.Unix()}) {
			x.from, x.to = max(x.from, from.Unix()), min(x.to, to.Unix())
			out = append(out, time.Unix(x.from, 0).In(loc).Format("2 15:04:05")+"-"+time.Unix(x.to, 0).In(loc).Format("15:04:05"))
		}
		return strings.Join(out, ", ")
	}
	report(at(2, 21, 30, 10), 30)
	report(at(2, 21, 40, 0), 10) // whole minutes reach into the one before
	report(at(3, 0, 20, 0), 40)  // over midnight
	report(at(4, 12, 0, 0), 90)  // imported by day: no time
	report(at(5, 12, 0, 1), 5)
	report(at(6, 23, 0, 0), 361) // days without Wi-Fi in one
	report(at(7, 9, 0, 0), 0)
	mustExec(t, st, `INSERT INTO reading_log (source, at, book_id, pages) VALUES ('hardcover', ?, 1, 20)`, at(8, 9, 0, 0).UTC())
	equal(t, "syncs", list(at(1, 0, 0, 0), at(20, 0, 0, 0)),
		"2 21:00:10-21:30:10, 2 21:30:10-21:40:00, 2 23:40:00-00:20:00, 5 11:55:01-12:00:01")
	equal(t, "cut at midnight, before", list(at(2, 0, 0, 0), at(3, 0, 0, 0)), "2 21:00:10-21:30:10, 2 21:30:10-21:40:00, 2 23:40:00-00:00:00")
	equal(t, "cut at midnight, after", list(at(3, 0, 0, 0), at(4, 0, 0, 0)), "3 00:00:00-00:20:00")

	// The Kobo's own list replaces what it overlaps, and only that. The report
	// at 21:30 was two sittings without Wi-Fi.
	own := func(volume string, from, to time.Time) {
		mustExec(t, st, `INSERT INTO kobo_sessions (volume, started_at, ended_at) VALUES (?, ?, ?)`, volume, from.Unix(), to.Unix())
	}
	own("a", at(2, 10, 0, 0), at(2, 10, 20, 0))
	own("a", at(2, 21, 20, 0), at(2, 21, 30, 10))
	own("b", at(2, 10, 10, 0), at(2, 10, 15, 0)) // inside another one
	equal(t, "with the Kobo's own list", list(at(1, 0, 0, 0), at(3, 0, 0, 0)),
		"2 10:00:00-10:20:00, 2 21:20:00-21:30:10, 2 21:30:10-21:40:00, 2 23:40:00-00:00:00")

	// Of another book's sitting a report only loses the time both have.
	report(at(9, 17, 0, 0), 60)
	own("c", at(9, 15, 59, 0), at(9, 16, 1, 0))
	own("d", at(9, 16, 20, 0), at(9, 16, 30, 0))
	equal(t, "other books listed", list(at(9, 0, 0, 0), at(10, 0, 0, 0)),
		"9 15:59:00-16:01:00, 9 16:01:00-16:20:00, 9 16:20:00-16:30:00, 9 16:30:00-17:00:00")
	// Known by its id, the book's own list wins without the same end.
	var uuid string
	if err := st.R.QueryRow(`SELECT uuid FROM books WHERE id = 1`).Scan(&uuid); err != nil {
		t.Fatal(err)
	}
	report(at(10, 17, 0, 0), 60)
	own(uuid, at(10, 16, 10, 0), at(10, 16, 40, 0))
	equal(t, "its own list", list(at(10, 0, 0, 0), at(11, 0, 0, 0)), "10 16:10:00-16:40:00")
	// Times stay when the book is deleted.
	mustExec(t, st, `INSERT INTO removed_reading (book_id, at, pages, minutes) VALUES (77, ?, 25, 30), (77, ?, 25, 30)`,
		at(11, 17, 0, 0).UTC(), at(12, 12, 0, 0).UTC())
	equal(t, "a deleted book", list(at(11, 0, 0, 0), at(13, 0, 0, 0)), "11 16:30:00-17:00:00")
}

// A break of up to a minute does not end a sitting; another book does.
func TestSittings(t *testing.T) {
	loc := vienna(t)
	at := func(h, m, sec int) int64 { return time.Date(2026, 5, 2, h, m, sec, 0, loc).Unix() }
	got := sittings([]span{
		{at(9, 0, 0), at(9, 20, 0), "1"}, {at(9, 21, 0), at(9, 31, 0), "1"}, // 30 minutes
		{at(9, 32, 1), at(9, 52, 1), "1"}, {at(9, 52, 1), at(10, 7, 1), "2"},
	}, loc, "2026-05-02", "2026-05-02")
	equal(t, "count", got.Count, 3)
	equal(t, "longest", got.LongestMinutes, 30)
	equal(t, "at nine", got.Hours[9], 58)
	if sittings(nil, loc, "2026-05-02", "2026-05-02") != nil {
		t.Error("sittings without any time")
	}
	// The three hours lie around a lone one.
	got = sittings([]span{{at(18, 0, 0), at(18, 30, 0), "1"}}, loc, "2026-05-02", "2026-05-02")
	equal(t, "best hours from", got.BestFrom, 17)
}

// A sitting over New Year is split between the years, however it is known.
func TestSittingOverNewYear(t *testing.T) {
	s, st := statsService(t, "2026-01-10")
	addBooks(t, st, 1, parseDay("2025-01-01"))
	end := time.Date(2026, 1, 1, 0, 20, 0, 0, vienna(t))
	mustExec(t, st, `INSERT INTO reading_log (source, at, book_id, minutes) VALUES ('library', ?, 1, 40)`, end.UTC())
	minutes := func(year int) int {
		t.Helper()
		h, err := s.StatsHabits(context.Background(), &year)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "years", fmt.Sprint(h.Years), "[2026 2025]")
		n := 0
		if h.Sittings != nil {
			for _, m := range h.Sittings.Hours {
				n += m
			}
		}
		return n
	}
	equal(t, "2025", minutes(2025), 20)
	equal(t, "2026", minutes(2026), 20)
	// The Kobo's own list has only the part after midnight.
	mustExec(t, st, `INSERT INTO kobo_sessions (volume, started_at, ended_at) SELECT uuid, ?, ? FROM books`, end.Unix()-900, end.Unix())
	minutes2 := func(year int) int {
		h, err := s.StatsHabits(context.Background(), &year)
		if err != nil {
			t.Fatal(err)
		}
		if h.Sittings == nil {
			return 0
		}
		return h.Sittings.LongestMinutes
	}
	equal(t, "listed, 2025", minutes2(2025), 0)
	equal(t, "listed, 2026", minutes2(2026), 15)
	equal(t, "listed, all years", minutes2(0), 15)
}

// In January the forecast goes by the last months, not by the first days.
func TestForecastInJanuary(t *testing.T) {
	s, st := statsService(t, "2026-01-01")
	books := []shelfBook{{id: 1, finish: "2026-01-01", pages: 300}, {id: 90, finish: "2026-02-01", pages: 300}}
	for i := range 8 {
		books = append(books, shelfBook{id: int64(i + 2), finish: addDays("2025-10-10", i*7), pages: 300})
	}
	shelve(t, st, books...)
	g, err := s.StatsGoal(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// 9 books in 90 days, for 364 more, and the two dated in the year.
	equal(t, "forecast", g.Forecast, 38)
	// A finish date still to come does not open a year.
	mustExec(t, st, `UPDATE hc_user_books SET finished_at = ? WHERE hc_book_id = 90`, parseDay("2027-02-01"))
	b, err := s.StatsBooks(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "years", fmt.Sprint(b.Years), "[2026 2025]")
}

// The journal has the steps of all copies of a book in one: they count once,
// for the copy that gained pages, whatever else was opened.
func TestJournalOfCopiesOffTheShelf(t *testing.T) {
	for _, read := range []int64{1, 2} {
		s, st := statsService(t, "2026-05-31")
		addBooks(t, st, 2, parseDay("2026-01-01"))
		mustExec(t, st, `INSERT INTO hc_books (id, title, fetched_at) VALUES (11, 'Book 11', ?)`, parseDay("2026-01-01"))
		mustExec(t, st, `UPDATE books SET hardcover_id = 11, page_count = 200`)
		day := func(d int) string {
			t.Helper()
			m, err := s.StatsMonth(context.Background(), "")
			if err != nil {
				t.Fatal(err)
			}
			out := ""
			for _, b := range m.Days[d-1].Books {
				out += fmt.Sprint(b.Key, ":", b.Pages, " ")
			}
			return out
		}
		logKobo(t, st, 3-read, "2026-05-05", 0, 0, 10)
		logKobo(t, st, read, "2026-05-05", 0, 0.5, 20)
		logPages(t, st, 11, "2026-05-05", 100)
		equal(t, "one copy read, the other opened", day(5), fmt.Sprint(read, ":100 ", 3-read, ":0 "))
		// Both read: 100 and 40 pages here, 160 in the journal.
		logKobo(t, st, read, "2026-05-06", 0, 0.5, 20)
		logKobo(t, st, 3-read, "2026-05-06", 0, 0.2, 20)
		logPages(t, st, 11, "2026-05-06", 160)
		if m, err := s.StatsMonth(context.Background(), ""); err != nil || m.Days[5].Pages != 160 {
			t.Errorf("both read: %d pages (%v), want 160", m.Days[5].Pages, err)
		}
		// Only opened: the journal's pages go to the copy with time.
		logKobo(t, st, read, "2026-05-07", 0.5, 0.5, 9)
		logPages(t, st, 11, "2026-05-07", 30)
		equal(t, "time only", day(7), fmt.Sprint(read, ":30 "))
	}
}

// A guess looks a while around the dates, and says nothing about other times.
func TestGuessLooksAroundTheDates(t *testing.T) {
	s, st := statsService(t, "2026-06-30")
	ctx := context.Background()
	shelve(t, st, shelfBook{id: 9, status: "reading", pages: 9000},
		shelfBook{id: 1, started: "2026-05-04", finish: "2026-05-05", pages: 300},
		shelfBook{id: 2, started: "2026-05-04", finish: "2026-05-05", pages: 300},
		shelfBook{id: 3, started: "2026-05-04", finish: "2026-05-05", pages: 300})
	logEveryDay(t, st, 9, "2026-01-01", "2026-06-30", 10)
	addBooks(t, st, 1, parseDay("2026-01-01"))
	mustExec(t, st, `UPDATE books SET hardcover_id = 1, page_count = 300 WHERE id = 1`)
	logKobo(t, st, 1, "2026-05-03", 0, 0.85, 120) // the start date is a day late
	logPages(t, st, 2, "2026-05-08", 250)         // synced after the finish
	logPages(t, st, 3, "2026-03-01", 200)         // another read, long before
	logPages(t, st, 3, "2026-05-04", 5)
	if got := listenedOf(t, s); fmt.Sprint(got) != "map[hc3:true guess]" {
		t.Errorf("listened = %v, want only hc3", got)
	}
	day := func(month, day string) CalendarDay {
		t.Helper()
		m, err := s.StatsMonth(ctx, month)
		if err != nil {
			t.Fatal(err)
		}
		return m.Days[parseDay(day).Day()-1]
	}
	equal(t, "the day before the start", day("2026-05", "2026-05-03").Pages, 265)
	equal(t, "the read long before", day("2026-03", "2026-03-01").Pages, 210)
	equal(t, "the guessed read's own pages", day("2026-05", "2026-05-04").Pages, 10)
	// The owner's word is about the book.
	if err := s.SetListened(ctx, 0, 3, true); err != nil {
		t.Fatal(err)
	}
	equal(t, "said by the owner", day("2026-03", "2026-03-01").Pages, 10)
}

// Where the logging stopped, a book without a log is no audiobook.
func TestGuessNeedsLoggingAround(t *testing.T) {
	s, st := statsService(t, "2026-06-30")
	shelve(t, st, shelfBook{id: 9, status: "reading", pages: 9000},
		shelfBook{id: 1, started: "2026-02-01", finish: "2026-02-02", pages: 300}, // 30 days with those around
		shelfBook{id: 2, started: "2026-05-01", finish: "2026-05-02", pages: 300})
	logEveryDay(t, st, 9, "2026-01-01", "2026-02-16", 10)
	logEveryDay(t, st, 9, "2026-05-01", "2026-05-09", 10) // 9 of 30
	if got := listenedOf(t, s); fmt.Sprint(got) != "map[hc1:true guess]" {
		t.Errorf("listened = %v, want only hc1", got)
	}
	logPages(t, st, 9, "2026-05-10", 10)
	if got := listenedOf(t, s); len(got) != 2 {
		t.Errorf("a third of the days logged: listened = %v, want both", got)
	}
}

// Further library copies of a shelved book count as that book.
func TestCopiesAreOneBook(t *testing.T) {
	s, st := statsService(t, "2026-05-31")
	ctx := context.Background()
	shelve(t, st, shelfBook{id: 10, started: "2026-05-01", finish: "2026-05-08", pages: 300, audio: true},
		shelfBook{id: 11, status: "ignored", pages: 200})
	addBooks(t, st, 4, parseDay("2026-01-01"))
	mustExec(t, st, `UPDATE books SET hardcover_id = 10, page_count = 300 WHERE id IN (1, 2)`)
	mustExec(t, st, `UPDATE books SET hardcover_id = 11, page_count = 200 WHERE id IN (3, 4)`)
	logKobo(t, st, 2, "2026-05-05", 0, 0.5, 20)
	logPages(t, st, 10, "2026-05-05", 150) // the same step in the journal
	pages := func() CalendarDay {
		t.Helper()
		m, err := s.StatsMonth(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		return m.Days[4]
	}
	d := pages()
	if d.Pages != 0 || d.Minutes != 20 || len(d.Books) != 1 || d.Books[0].Key != "1" {
		t.Errorf("listened to, read a little in the second copy: %+v", d)
	}
	// Said of the second copy, it is said of the book.
	if err := s.SetListened(ctx, 2, 0, false); err != nil {
		t.Fatal(err)
	}
	if d = pages(); d.Pages != 150 || len(d.Books) != 1 || d.Books[0].Key != "1" {
		t.Errorf("read: %+v, want 150 pages once", d)
	}
	if l, err := s.library(ctx); err != nil || l.heardBook(2) {
		t.Errorf("the second copy's page still says listened (%v)", err)
	}
	// Off the shelf each copy is its own book; the journal follows the one read.
	logKobo(t, st, 4, "2026-05-05", 0, 0.5, 20)
	logPages(t, st, 11, "2026-05-05", 100)
	if d = pages(); d.Pages != 250 || len(d.Books) != 2 || d.Books[1].Key != "4" {
		t.Errorf("a book off the shelf: %+v, want 100 pages more, for book 4", d)
	}
}

// The goal does not finish a book twice, and does not forecast one listened to.
func TestGoalNextIsNotCountedYet(t *testing.T) {
	s, st := statsService(t, "2026-12-30")
	ctx := context.Background()
	shelve(t, st, shelfBook{id: 10, finish: "2026-12-29", pages: 300}, shelfBook{id: 11, status: "reading", pages: 300},
		shelfBook{id: 12, status: "reading", pages: 300, audio: true}, shelfBook{id: 13, finish: "2025-06-01", pages: 300})
	addBooks(t, st, 5, parseDay("2026-01-01"))
	for id, hc := range map[int]int{1: 10, 2: 11, 3: 11, 4: 12, 5: 13} {
		mustExec(t, st, `UPDATE books SET hardcover_id = ?, page_count = 300 WHERE id = ?`, hc, id)
	}
	next := func(want string) {
		t.Helper()
		g, err := s.StatsGoal(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if g.Next != nil {
			got = fmt.Sprint(g.Next.Key, " ", g.Next.PagesLeft)
		}
		equal(t, "next", got, want)
	}
	reading := func(id int64, progress float64) {
		setState(t, st, id, "reading", tp(parseDay("2026-12-01")), nil, nil)
		mustExec(t, st, `UPDATE reading_states SET progress = ? WHERE book_id = ?`, progress, id)
	}
	reading(1, 0.9)
	reading(4, 0.9)
	next("")
	reading(5, 0.5) // read last year, again now
	next("5 150")
	reading(2, 0.8)
	reading(3, 0.8)
	next("2 60")
	for d := "2026-12-01"; d <= "2026-12-30"; d = addDays(d, 1) {
		mustExec(t, st, `INSERT INTO reading_log (source, at, book_id, minutes) VALUES ('library', ?, 2, 600)`, parseDay(d).Add(10*time.Hour))
	}
	g, err := s.StatsGoal(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "forecast: the counted one, the two copies once, the reread", g.Forecast, 3)
}

// Everything the calendar shows can be reached.
func TestPeriodsReachBackToStarts(t *testing.T) {
	s, st := statsService(t, "2026-06-30")
	ctx := context.Background()
	shelve(t, st, shelfBook{id: 1, started: "2025-12-20", finish: "2026-01-08", pages: 200},
		shelfBook{id: 2, status: "want", started: "2024-05-01", pages: 200})
	m, err := s.StatsMonth(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "first month", m.First, "2025-12")
	y, err := s.StatsYear(ctx, ptr(2025))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "years", fmt.Sprint(y.Years), "[2026 2025]")
	equal(t, "estimated in 2025", y.Sum.EstimatedPages, 120)
	all, err := s.StatsYears(ctx)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "scopes", fmt.Sprint(all.Scopes), "[2026 2025]")
	equal(t, "shelves", len(all.Years), 1) // nothing finished in 2025
	b, err := s.StatsBooks(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "years of the Books page", fmt.Sprint(b.Years), "[2026]")

	at := time.Date(2025, 10, 3, 20, 0, 0, 0, vienna(t))
	mustExec(t, st, `INSERT INTO kobo_sessions (volume, started_at, ended_at) VALUES ('a', ?, ?)`, at.Unix(), at.Unix()+600)
	h, err := s.StatsHabits(ctx, ptr(0))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "years of Habits", fmt.Sprint(h.Years), "[2026 2025]")
	if h.Sittings == nil || h.Sittings.From != "2025-10-03" {
		t.Errorf("sittings of all years = %+v, want the one of October", h.Sittings)
	}
}

// The picture is kept between two questions, and never outlives a write, the
// day, or what a caller does with its answer.
func TestKeptPicture(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, vienna(t))
	s, st := newService(t, now)
	shelve(t, st, shelfBook{id: 1, started: "2026-06-01", finish: "2026-06-05", pages: 300})
	picture := func() *library {
		t.Helper()
		l, err := s.library(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	finished := func() int {
		t.Helper()
		m, err := s.StatsMonth(ctx, "2026-06")
		if err != nil {
			t.Fatal(err)
		}
		return m.Sum.Books
	}
	first := picture()
	if finished() != 1 || picture() != first {
		t.Fatal("made again although nothing changed")
	}

	m, err := s.StatsMonth(ctx, "2026-06")
	if err != nil || len(m.Books) != 1 {
		t.Fatalf("%d books (%v)", len(m.Books), err)
	}
	m.Books[0].CoverURL = "changed by the API"
	if again, _ := s.StatsMonth(ctx, "2026-06"); again.Books[0].CoverURL != "" {
		t.Error("an answer is part of the kept picture")
	}

	shelve(t, st, shelfBook{id: 2, started: "2026-06-06", finish: "2026-06-10", pages: 200})
	if n := finished(); n != 2 {
		t.Errorf("%d books finished after another one, want 2", n)
	}
	if err := s.SetListened(ctx, 0, 2, true); err != nil {
		t.Fatal(err)
	}
	if m, err := s.StatsMonth(ctx, "2026-06"); err != nil || m.Sum.Listened != 1 {
		t.Errorf("listened %d (%v), want 1", m.Sum.Listened, err)
	}

	before := picture()
	s.Now = func() time.Time { return now.AddDate(0, 0, 1) }
	if l := picture(); l == before || l.today != "2026-06-16" {
		t.Errorf("the next day still shows %s", l.today)
	}
}
