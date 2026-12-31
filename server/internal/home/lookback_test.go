package home

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"
)

// at is an evening in June 2026, in Vienna.
func june(t *testing.T, day int) time.Time {
	return time.Date(2026, 6, day, 21, 0, 0, 0, vienna(t))
}

// readBook is a finished book of 400 pages, read from 1 to 12 June, with a
// day's pages and minutes per entry of days.
func readBook(t *testing.T, s *Service, id int64, days map[int][2]int) {
	t.Helper()
	addBook(t, s, id, 400, nil)
	setState(t, s.Store, id, "read", tp(june(t, 1)), tp(june(t, 12)), nil)
	mustExec(t, s.Store, `INSERT INTO listened_books (book_id, listened, updated_at) VALUES (?, 0, ?)`, id, s.now().UTC())
	for d, x := range days {
		logDay(t, s, id, june(t, d), x[0], x[1])
	}
}

func logDay(t *testing.T, s *Service, id int64, at time.Time, pages, minutes int) {
	t.Helper()
	mustExec(t, s.Store, `INSERT INTO reading_log (source, at, book_id, progress_was, progress, minutes) VALUES ('library', ?, ?, 0, ?, ?)`,
		at.UTC(), id, float64(pages)/400, minutes)
}

func bookStats(t *testing.T, s *Service, id int64) BookStats {
	t.Helper()
	st, err := s.BookStats(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// The figures of a read: days in order, the one with the most minutes, the
// usual one, the most days in a row. Reading outside the
// dates is not part of it.
func TestLookBack(t *testing.T) {
	s, _ := newService(t, june(t, 20))
	readBook(t, s, 1, map[int][2]int{
		1:  {30, 60},
		2:  {0, 70}, // offline: the pages come with the next sync
		3:  {90, 60},
		5:  {55, 50},
		6:  {15, 10},
		7:  {60, 120}, // the longest
		8:  {80, 40},
		12: {70, 45},
		14: {20, 30}, // after it
	})
	st := bookStats(t, s, 1)
	lb := st.LookBack
	if lb == nil || !lb.Timed {
		t.Fatalf("look back %+v", lb)
	}
	got := ""
	for _, d := range lb.Days {
		got += fmt.Sprintf("%s:%d/%d ", d.Day[8:], d.Pages, d.Minutes)
	}
	if want := "01:30/60 02:0/70 03:90/60 05:55/50 06:15/10 07:60/120 08:80/40 12:70/45 "; got != want {
		t.Errorf("days %s\nwant %s", got, want)
	}
	if lb.Longest != (LookBackDay{"2026-06-07", 60, 120}) {
		t.Errorf("longest %+v", lb.Longest)
	}
	if lb.Usual != 55 { // between the 50 and the 60 of 10, 40, 45, 50, 60, 60, 70, 120
		t.Errorf("usual day %d min", lb.Usual)
	}
	if lb.RunDays != 4 || lb.RunFrom != "2026-06-05" || lb.RunTo != "2026-06-08" {
		t.Errorf("run %d from %s to %s", lb.RunDays, lb.RunFrom, lb.RunTo)
	}
	if st.MinutesSpent != 455 {
		t.Errorf("%d min, want the 455 from start to finish", st.MinutesSpent)
	}
}

// Before the times were logged only the pages of a day are known: they take
// the minutes' place, and nothing is said about time or speed.
func TestLookBackPagesOnly(t *testing.T) {
	s, _ := newService(t, june(t, 20))
	readBook(t, s, 1, map[int][2]int{1: {100, 0}, 3: {150, 5}, 4: {50, 0}})
	st := bookStats(t, s, 1)
	if lb := st.LookBack; lb == nil || lb.Timed || lb.Longest.Day != "2026-06-03" || lb.Usual != 100 || lb.RunDays != 2 {
		t.Errorf("look back %+v", lb)
	}
	if st.MinutesSpent != 0 {
		t.Errorf("5 minutes for 300 pages shown as reading time: %d", st.MinutesSpent)
	}
}

// No look back without enough to look at: one day only, less than half
// logged, listened to, not finished, no dates.
func TestLookBackAbsent(t *testing.T) {
	s, st := newService(t, june(t, 20))
	readBook(t, s, 1, map[int][2]int{3: {400, 300}})
	readBook(t, s, 2, map[int][2]int{3: {90, 20}, 4: {100, 20}})
	full := map[int][2]int{3: {200, 200}, 4: {200, 200}}
	readBook(t, s, 3, full)
	mustExec(t, st, `UPDATE listened_books SET listened = 1 WHERE book_id = 3`)
	readBook(t, s, 4, full)
	mustExec(t, st, `UPDATE reading_states SET status = 'reading', finished_at = NULL WHERE book_id = 4`)
	readBook(t, s, 5, full)
	mustExec(t, st, `UPDATE reading_states SET started_at = NULL WHERE book_id = 5`)
	readBook(t, s, 6, nil)
	readBook(t, s, 7, full)
	readBook(t, s, 8, map[int][2]int{3: {99, 110}, 4: {100, 110}}) // enough minutes, but not half of the pages
	readBook(t, s, 9, map[int][2]int{3: {100, 110}, 4: {100, 110}})
	for id := int64(1); id <= 9; id++ {
		if lb := bookStats(t, s, id).LookBack; (lb != nil) != (id == 7 || id == 9) {
			t.Errorf("book %d: %+v", id, lb)
		}
	}
}

// The Kobo's running total begins when the book is sent to it and does not
// end with a read; the log knows the days. The more complete one counts.
func TestMinutesSpent(t *testing.T) {
	s, st := newService(t, june(t, 20))
	total := func(id int64, minutes int) {
		mustExec(t, st, `INSERT INTO kobo_reading (book_id, status, spent_minutes, last_modified) VALUES (?, 'Finished', ?, ?)`, id, minutes, june(t, 12).UTC())
	}
	// Times imported from before the Kobo's total: the log has more.
	readBook(t, s, 1, map[int][2]int{2: {200, 200}, 3: {200, 180}})
	total(1, 100)
	// The total has minutes that belong to no day.
	readBook(t, s, 2, map[int][2]int{2: {200, 200}, 3: {200, 180}})
	total(2, 390)
	// Read once before, in March: that time is not this read's.
	readBook(t, s, 3, map[int][2]int{2: {200, 200}, 3: {200, 180}})
	logDay(t, s, 3, time.Date(2026, 3, 5, 21, 0, 0, 0, vienna(t)), 400, 300)
	total(3, 685)
	// A little before the start is not another read: dates are typed in later.
	readBook(t, s, 4, map[int][2]int{2: {200, 200}, 3: {200, 180}})
	logDay(t, s, 4, june(t, 1).AddDate(0, 0, -2), 10, 15)
	total(4, 395)
	// Hardly anything logged: the Kobo's total stands, as it always did.
	readBook(t, s, 5, map[int][2]int{2: {20, 10}})
	total(5, 60)
	for id, want := range map[int64]int{1: 380, 2: 390, 3: 385, 4: 395, 5: 60} {
		if got := bookStats(t, s, id).MinutesSpent; got != want {
			t.Errorf("book %d: %d min, want %d", id, got, want)
		}
	}
}

// The accent is that of the cover the book has now.
func TestBookStatsAccent(t *testing.T) {
	s, st := newService(t, june(t, 20))
	addBook(t, s, 1, 100, nil)
	mustExec(t, st, `UPDATE books SET cover_version = 2`)
	mustExec(t, st, `INSERT INTO cover_palettes (book_id, cover_version, colors, accent) VALUES (1, 1, '[]', '#885900')`)
	if got := bookStats(t, s, 1).Accent; got != "" {
		t.Errorf("accent %q of the old cover", got)
	}
	mustExec(t, st, `UPDATE cover_palettes SET cover_version = 2`)
	if got := bookStats(t, s, 1).Accent; got != "#885900" {
		t.Errorf("accent %q", got)
	}
}

// Only what this copy's running total really counted comes off it: not the
// times of another copy, and not imported ones.
func TestMinutesSpentOther(t *testing.T) {
	s, st := newService(t, june(t, 20))
	total := func(id int64, minutes int) {
		mustExec(t, st, `INSERT INTO kobo_reading (book_id, status, spent_minutes, last_modified) VALUES (?, 'Finished', ?, ?)`, id, minutes, june(t, 12).UTC())
	}
	march := time.Date(2026, 3, 5, 21, 0, 0, 0, vienna(t))
	days := map[int][2]int{2: {200, 40}, 3: {200, 40}} // too fast to be all of the reading
	for id := int64(1); id <= 4; id++ {
		readBook(t, s, id, days)
	}
	mustExec(t, st, `INSERT INTO hc_books (id, title, fetched_at) VALUES (900, 'T', current_timestamp)`)
	mustExec(t, st, `INSERT INTO hc_user_books (hc_book_id, user_book_id, status, fetched_at) VALUES (900, 900, 'read', current_timestamp)`)
	mustExec(t, st, `UPDATE books SET hardcover_id = 900 WHERE id IN (1, 2)`)
	logDay(t, s, 1, march, 400, 300) // the other copy
	total(2, 260)
	logDay(t, s, 3, time.Date(2026, 3, 5, 12, 0, 0, 0, vienna(t)), 0, 14) // imported by day
	total(3, 260)
	logDay(t, s, 4, march, 400, 100) // this copy, on this total
	total(4, 260)
	for id, want := range map[int64]int{2: 260, 3: 260, 4: 160} {
		if got := bookStats(t, s, id).MinutesSpent; got != want {
			t.Errorf("book %d: %d min, want %d", id, got, want)
		}
	}
	l, err := s.library(t.Context())
	if err != nil || l.key(1) != l.key(2) {
		t.Fatalf("books 1 and 2 are not copies of one: %v", err)
	}
}

// The speed of a read against the middle one of the others: by the hour with
// reading times, else by the day. Books listened to say nothing.
func TestCompareSpeed(t *testing.T) {
	s, st := newService(t, june(t, 20))
	hours := func(id int64, n int) { // 400 pages in n hours
		readBook(t, s, id, map[int][2]int{2: {150, n * 30}, 3: {150, n * 30}})
	}
	hours(1, 6)
	for i, n := range []int{8, 10, 4, 8} {
		hours(int64(i+2), n)
	}
	if v := bookStats(t, s, 1).LookBack.Speed; v != nil {
		t.Errorf("compared with four books: %+v", v)
	}
	// Day 4 brought the pages of day 3 (offline); the 40 of day 6 have no time.
	readBook(t, s, 6, map[int][2]int{2: {100, 200}, 3: {0, 232}, 4: {200, 0}, 6: {40, 0}})
	hours(7, 4)
	mustExec(t, st, `UPDATE listened_books SET listened = 1 WHERE book_id = 7`)
	// 400 in 6 hours, of 40, 50, 50, 50, 100
	if v := bookStats(t, s, 1).LookBack.Speed; v == nil || math.Round(v.Speed) != 67 || v.Usual != 50 || v.Percent != 33 {
		t.Errorf("%+v, want 67 of 50, 33 percent", v)
	}
	// Twice as fast as usual: part of it was listened to or read elsewhere.
	if v := bookStats(t, s, 4).LookBack.Speed; v != nil {
		t.Errorf("a speed nobody read at: %+v", v)
	}
	if v := bookStats(t, s, 6).LookBack.Speed; v == nil || v.Speed != 50 || v.Usual != 50 || v.Percent != 0 {
		t.Errorf("book with offline days: %+v", v)
	}
	// The time shown on the page is the one that counts.
	mustExec(t, st, `INSERT INTO kobo_reading (book_id, status, spent_minutes, last_modified) VALUES (1, 'Finished', 600, ?)`, june(t, 12).UTC())
	if v := bookStats(t, s, 1).LookBack.Speed; v == nil || v.Speed != 40 || v.Percent != -20 {
		t.Errorf("with the Kobo's total: %+v", v)
	}
	// Only pages: 400 in 4 days, the others in 12.
	readBook(t, s, 8, map[int][2]int{1: {200, 0}, 3: {200, 0}})
	mustExec(t, st, `UPDATE reading_states SET finished_at = ? WHERE book_id = 8`, june(t, 4).UTC())
	if v := bookStats(t, s, 8).LookBack.Speed; v == nil || v.Speed != 100 || v.Percent != 200 {
		t.Errorf("by the day: %+v", v)
	}
}

// A book partly listened to is in neither the speeds nor the average of the
// Habits page, also while it is still being read.
func TestHabitsLeaveOutListened(t *testing.T) {
	s, st := newService(t, june(t, 20))
	hours := func(id int64, n int) { // 400 pages in n hours
		readBook(t, s, id, map[int][2]int{2: {200, n * 30}, 3: {200, n * 30}})
	}
	speeds := func() string {
		h, err := s.StatsHabits(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(h.Speeds, h.PagesPerHour)
	}
	hours(1, 4)
	for id := int64(2); id <= 5; id++ {
		hours(id, 8)
	}
	if got, want := speeds(), "[{1 100} {2 50} {3 50} {4 50} {5 50}] 55.6"; got != want {
		t.Errorf("with four books to compare with: %s, want %s", got, want)
	}
	hours(6, 8)
	hours(7, 4)
	mustExec(t, st, `UPDATE reading_states SET status = 'reading', finished_at = NULL WHERE book_id = 7`)
	if got, want := speeds(), "[{2 50} {3 50} {4 50} {5 50} {6 50}] 50"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}
