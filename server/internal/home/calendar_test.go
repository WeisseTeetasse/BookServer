package home

// Calendar edges in the owner's zone (Europe/Vienna): nights around midnight,
// the 23 and 25 hour days of the clock changes, New Year, and dates without a
// time. In 2026 the clocks go forward on 29 March and back on 25 October.

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

func utcTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v.UTC()
}

// Kobo reports go through the database triggers into the pages and minutes of
// the local day; every calendar day is listed once, also the short and the long one.
func TestKoboReadingPerLocalDay(t *testing.T) {
	type report struct {
		at      string // UTC, as a Kobo sends it
		percent float64
		minutes int // total so far
	}
	cases := []struct {
		name        string
		now         string
		reports     []report // the first one carries older reading and counts for no day
		want        []Day
		yearMinutes int
		perDay      float64 // the year's minutes over the days since the first of them
	}{
		{
			name: "clocks go forward", now: "2026-03-30T10:00:00Z",
			reports: []report{
				{"2026-03-27T11:00:00Z", 5, 500},
				{"2026-03-28T22:30:00Z", 15, 530}, // 28 March 23:30
				{"2026-03-28T23:30:00Z", 35, 550}, // 29 March 00:30
				{"2026-03-29T01:30:00Z", 40, 560}, // 29 March 03:30, an hour after 01:30
				{"2026-03-29T21:30:00Z", 45, 570}, // 29 March 23:30
				{"2026-03-29T22:30:00Z", 55, 605}, // 30 March 00:30
			},
			want:        []Day{{"2026-03-28", 10, 30, 1}, {"2026-03-29", 30, 40, 1}, {"2026-03-30", 10, 35, 1}},
			yearMinutes: 105, perDay: 35,
		},
		{
			name: "clocks go back", now: "2026-10-26T10:00:00Z",
			reports: []report{
				{"2026-10-23T10:00:00Z", 5, 500},
				{"2026-10-24T21:30:00Z", 15, 530}, // 24 October 23:30
				{"2026-10-24T22:30:00Z", 35, 550}, // 25 October 00:30
				{"2026-10-25T00:30:00Z", 40, 560}, // 25 October 02:30, summer time
				{"2026-10-25T01:30:00Z", 45, 570}, // 25 October 02:30 again, winter time
				{"2026-10-25T22:30:00Z", 50, 580}, // 25 October 23:30
				{"2026-10-25T23:30:00Z", 60, 600}, // 26 October 00:30
			},
			want:        []Day{{"2026-10-24", 10, 30, 1}, {"2026-10-25", 35, 50, 1}, {"2026-10-26", 10, 20, 1}},
			yearMinutes: 100, perDay: 100.0 / 3,
		},
		{
			name: "New Year", now: "2027-01-01T10:00:00Z",
			reports: []report{
				{"2026-12-30T11:00:00Z", 5, 500},
				{"2026-12-31T22:30:00Z", 15, 530}, // 31 December 23:30
				{"2026-12-31T23:30:00Z", 35, 550}, // 1 January 00:30
			},
			want:        []Day{{"2026-12-31", 10, 30, 1}, {"2027-01-01", 20, 20, 1}},
			yearMinutes: 20, perDay: 20,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			now := utcTime(t, c.now).In(vienna(t))
			s, st := newService(t, now)
			addBook(t, s, 1, 100, nil)
			setState(t, st, 1, "reading", nil, nil, nil)
			for i, r := range c.reports {
				mustExec(t, st, `INSERT INTO kobo_reading (book_id, status, progress_percent, spent_minutes, last_modified)
					VALUES (1, 'Reading', ?, ?, ?) ON CONFLICT (book_id) DO UPDATE SET progress_percent = excluded.progress_percent,
					spent_minutes = excluded.spent_minutes, last_modified = excluded.last_modified`, r.percent, r.minutes, utcTime(t, r.at))
				if i > 0 { // the Kobo sync logs the step to its last total; the first report only sets the start
					mustExec(t, st, `INSERT INTO reading_log (source, at, book_id, minutes) VALUES ('library', ?, 1, ?)`,
						utcTime(t, r.at), r.minutes-c.reports[i-1].minutes)
				}
			}
			got, err := s.Stats(context.Background(), 30)
			if err != nil {
				t.Fatal(err)
			}
			// 30 calendar days up to today, counted in UTC where every day has 24 hours.
			var days, want []string
			today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
			for i := 29; i >= 0; i-- {
				want = append(want, today.Add(-time.Duration(i)*24*time.Hour).Format(time.DateOnly))
			}
			var read []Day
			for _, d := range got.Days {
				days = append(days, d.Day)
				if d.Books > 0 {
					read = append(read, d)
				}
			}
			if !slices.Equal(days, want) {
				t.Errorf("days listed: %v\nwant %v", days, want)
			}
			if !slices.Equal(read, c.want) {
				t.Errorf("reading days %+v\nwant %+v", read, c.want)
			}
			if got.YearMinutes != c.yearMinutes || got.MinutesPerDay != c.perDay {
				t.Errorf("year %d min, %v a day; want %d and %v", got.YearMinutes, got.MinutesPerDay, c.yearMinutes, c.perDay)
			}
		})
	}
}

// A streak runs on over New Year, also when the nights are read on either side of midnight.
func TestStreakOverNewYear(t *testing.T) {
	loc := vienna(t)
	s, st := newService(t, time.Date(2027, 1, 3, 8, 0, 0, 0, loc)) // nothing read yet today
	addBook(t, s, 1, 100, nil)
	for _, at := range []string{
		"2026-12-28T22:30:00Z", // 28 December 23:30
		// 29 December is missed
		"2026-12-29T23:30:00Z", // 30 December 00:30
		"2026-12-31T22:30:00Z", // 31 December 23:30
		"2026-12-31T23:30:00Z", // 1 January 00:30
		"2027-01-02T22:30:00Z", // 2 January 23:30
	} {
		logStep(t, st, 1, utcTime(t, at))
	}
	sk, err := s.Streak(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"2026-12-28", "2026-12-30", "2026-12-31", "2027-01-01", "2027-01-02"}
	if !slices.Equal(dayNames(sk.Days), want) || sk.Current != 4 || sk.Longest != 4 {
		t.Errorf("days %v, current %d, longest %d; want %v, 4 and 4", dayNames(sk.Days), sk.Current, sk.Longest, want)
	}
}

// Reading time imported from a Kobo's own database is stored as one row per day at
// noon in Vienna, written as text. A whole year of it is one unbroken streak, over both clock changes.
func TestImportedMinutesWholeYear(t *testing.T) {
	loc := vienna(t)
	s, st := newService(t, time.Date(2026, 12, 19, 12, 0, 0, 0, loc))
	addBook(t, s, 1, 100, nil)
	n := 0
	first := time.Date(2025, 12, 15, 0, 0, 0, 0, time.UTC) // the Monday 53 weeks start on
	for d := first; !d.After(time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)); d = d.Add(24 * time.Hour) {
		noon := time.Date(d.Year(), d.Month(), d.Day(), 12, 0, 0, 0, loc).UTC()
		mustExec(t, st, `INSERT INTO reading_log (source, at, book_id, minutes) VALUES ('library', ?, 1, 2)`,
			noon.Format("2006-01-02 15:04:05 +0000 UTC"))
		n++
	}
	sk, err := s.Streak(context.Background(), 53)
	if err != nil {
		t.Fatal(err)
	}
	if len(sk.Days) != n || sk.Current != n || sk.Longest != n {
		t.Errorf("%d days, current %d, longest %d; want %d each", len(sk.Days), sk.Current, sk.Longest, n)
	}
	for _, d := range sk.Days {
		if d.Minutes != 2 {
			t.Errorf("%s: %d minutes, want 2", d.Day, d.Minutes)
		}
	}
	got, err := s.Stats(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.YearMinutes != 2*353 || got.MinutesPerDay != 2 { // 19 December is day 353
		t.Errorf("year %d min, %v a day; want %d and 2", got.YearMinutes, got.MinutesPerDay, 2*353)
	}
}

// A journal entry that Hardcover dates to a day stays on that day, whatever day its time falls on here.
func TestDatedEntriesKeepTheirDay(t *testing.T) {
	s, st := newService(t, time.Date(2027, 1, 2, 12, 0, 0, 0, vienna(t)))
	for i, e := range []struct{ day, at string }{
		{"2026-12-19", "2026-12-19T00:00:00Z"},
		{"2026-12-31", "2026-12-31T23:30:00Z"}, // 1 January here
		{"2027-01-01", "2026-12-31T22:30:00Z"}, // 31 December here
	} {
		mustExec(t, st, `INSERT INTO reading_log (source, at, day, hc_book_id, pages, hc_journal_id) VALUES ('hardcover', ?, ?, 800, ?, ?)`,
			utcTime(t, e.at), e.day, i+1, i+1)
	}
	got, err := s.Stats(context.Background(), 15) // from 19 December
	if err != nil {
		t.Fatal(err)
	}
	var read []Day
	for _, d := range got.Days {
		if d.Books > 0 {
			read = append(read, d)
		}
	}
	want := []Day{{"2026-12-19", 1, 0, 1}, {"2026-12-31", 2, 0, 1}, {"2027-01-01", 3, 0, 1}}
	if !slices.Equal(read, want) {
		t.Errorf("reading days %+v, want %+v", read, want)
	}
}

// Start and finish are local days, and a date without a time (stored as midnight
// UTC) keeps its date. Both days count towards the days a book took.
func TestBookStatsDatesAtTheEdges(t *testing.T) {
	s, st := newService(t, time.Date(2027, 1, 10, 12, 0, 0, 0, vienna(t)))
	for i, c := range []struct {
		name, started, finished string
		from, to                string
		days                    int
	}{
		{"24 hours over the short day", "2026-03-28T22:30:00Z", "2026-03-29T22:30:00Z", "2026-03-28", "2026-03-30", 3},
		{"the long day and its neighbours", "2026-10-23T22:30:00Z", "2026-10-26T22:30:00Z", "2026-10-24", "2026-10-26", 3},
		{"an hour around New Year", "2026-12-31T22:30:00Z", "2026-12-31T23:30:00Z", "2026-12-31", "2027-01-01", 2},
		{"dates only, one day", "2026-12-19T00:00:00Z", "2026-12-19T00:00:00Z", "2026-12-19", "2026-12-19", 1},
		{"dates only, over the short day", "2026-03-28T00:00:00Z", "2026-03-30T00:00:00Z", "2026-03-28", "2026-03-30", 3},
	} {
		id := int64(i + 1)
		addBook(t, s, id, 300, nil)
		setState(t, st, id, "read", tp(utcTime(t, c.started)), tp(utcTime(t, c.finished)), nil)
		got, err := s.BookStats(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		dayIs(t, c.name+": started", got.Started, c.from)
		dayIs(t, c.name+": finished", got.Finished, c.to)
		if got.Days != c.days {
			t.Errorf("%s: %d days, want %d", c.name, got.Days, c.days)
		}
	}
}

// Hardcover's finish dates have no time: 31 December belongs to the old year and December, 1 January to the new one.
func TestHardcoverFinishDatesAtNewYear(t *testing.T) {
	s, st := newService(t, time.Date(2027, 1, 1, 0, 30, 0, 0, vienna(t))) // still 2026 in UTC
	finishedOnHC(t, st, 1, "2026-12-30", "2026-12-31", `[]`, 100)
	finishedOnHC(t, st, 2, "2026-12-31", "2027-01-01", `[]`, 200)
	got, err := s.Stats(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.Year != 2027 || got.YearBooks != 1 || got.YearPages != 200 || got.FinishTime.FastestDays != 2 {
		t.Errorf("year %d: %d books, %d pages, %d days; want 2027: 1, 200, 2", got.Year, got.YearBooks, got.YearPages, got.FinishTime.FastestDays)
	}
	if last := got.Months[10:]; fmt.Sprint(last) != "[{2026-12 1} {2027-01 1}]" {
		t.Errorf("last months %v, want one book each in 2026-12 and 2027-01", last)
	}
}

// An even pace counts calendar days: the hour lost or won by a clock change is no part of a day.
func TestPaceOverClockChange(t *testing.T) {
	loc := vienna(t)
	for _, c := range []struct {
		start, end string
		today      time.Time
		expected   float64
	}{
		// 100 pages for each of the 365 days.
		{"2026-01-01", "2026-12-31", time.Date(2026, 3, 28, 0, 0, 0, 0, loc), 8700},
		{"2026-01-01", "2026-12-31", time.Date(2026, 3, 29, 0, 0, 0, 0, loc), 8800},
		{"2026-01-01", "2026-12-31", time.Date(2026, 6, 15, 0, 0, 0, 0, loc), 16600},
		{"2026-01-01", "2026-12-31", time.Date(2026, 10, 25, 0, 0, 0, 0, loc), 29800},
		// 10 days with the long one among them: 3650 a day.
		{"2026-10-20", "2026-10-29", time.Date(2026, 10, 24, 0, 0, 0, 0, loc), 18250},
	} {
		p := PaceOf(Goal{Goal: 36500, Progress: 20000, StartDate: c.start, EndDate: c.end}, c.today)
		if p.Expected != c.expected || p.Ahead != 20000-c.expected {
			t.Errorf("%s to %s on %s: expected %v, ahead %v; want %v and %v", c.start, c.end, c.today.Format(time.DateOnly),
				p.Expected, p.Ahead, c.expected, 20000-c.expected)
		}
	}
}
