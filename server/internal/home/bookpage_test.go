package home

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"testing"
	"time"
)

// A library row in reading_log: progress from `was` to `p` at `at`, plus Kobo minutes.
func logProgress(t *testing.T, s *Service, book int64, at time.Time, was, p float64, minutes int) {
	t.Helper()
	mustExec(t, s.Store, `INSERT INTO reading_log (source, at, book_id, progress_was, progress, minutes) VALUES ('library', ?, ?, ?, ?, ?)`,
		at.UTC(), book, was, p, minutes)
}

func addBook(t *testing.T, s *Service, id int64, pages any, hcID any) {
	t.Helper()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mustExec(t, s.Store, `INSERT INTO books (id, uuid, title, sort_title, page_count, hardcover_id, added_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, "uuid-"+string(rune('a'+id)), "Book", "Book", pages, hcID, at, at)
}

func dayIs(t *testing.T, what string, got *time.Time, want string) {
	t.Helper()
	if want == "" {
		if got != nil {
			t.Errorf("%s = %v, want none", what, got)
		}
		return
	}
	if got == nil || got.Format(time.DateOnly) != want {
		t.Errorf("%s = %v, want %s", what, got, want)
	}
}

// Habits: pace over the days since the first reading day of the last 30,
// minutes per page measured once the Kobo reported an hour.
func TestHabits(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 20, 0, 0, 0, vienna(t))
	s, _ := newService(t, now)

	h, err := s.Habits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.PagesPerDay != 0 || h.MinutesPerPage != DefaultMinutesPerPage || h.Measured {
		t.Errorf("empty library: %+v", h)
	}

	addBook(t, s, 1, 300, nil)
	logProgress(t, s, 1, time.Date(2026, 6, 6, 21, 0, 0, 0, now.Location()), 0, 0.1, 30)    // 30 pages
	logProgress(t, s, 1, time.Date(2026, 6, 10, 21, 0, 0, 0, now.Location()), 0.1, 0.3, 60) // 60 pages
	logProgress(t, s, 1, time.Date(2026, 4, 1, 21, 0, 0, 0, now.Location()), 0, 0.5, 600)   // outside the window
	h, err = s.Habits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 90 pages over 6 to 15 June (10 days); 90 minutes for 90 pages.
	if h.PagesPerDay != 9 || h.MinutesPerPage != 1 || !h.Measured {
		t.Errorf("habits %+v, want 9 p/day, 1 min/page measured", h)
	}
}

// Too little Kobo time keeps the default speed; a few pages give no pace.
func TestHabitsTooLittle(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 20, 0, 0, 0, vienna(t))
	s, _ := newService(t, now)
	addBook(t, s, 1, 100, nil)
	logProgress(t, s, 1, now.Add(-time.Hour), 0, 0.1, 20) // 10 pages, 20 minutes
	h, err := s.Habits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.PagesPerDay != 0 || h.Measured || h.MinutesPerPage != DefaultMinutesPerPage {
		t.Errorf("habits %+v", h)
	}
}

func TestBookStatsReading(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	now := time.Date(2026, 6, 15, 20, 0, 0, 0, loc)
	s, _ := newService(t, now)
	addBook(t, s, 1, 300, nil) // gives the habits: 9 p/day, 1 min/page
	logProgress(t, s, 1, time.Date(2026, 6, 6, 21, 0, 0, 0, loc), 0, 0.1, 30)
	logProgress(t, s, 1, time.Date(2026, 6, 10, 21, 0, 0, 0, loc), 0.1, 0.3, 60)

	addBook(t, s, 2, 400, nil)
	// Started late on 6 June Vienna time, which is still 6 June locally.
	mustExec(t, s.Store, `INSERT INTO reading_states (book_id, status, progress, started_at, updated_at) VALUES (2, 'reading', 0.25, ?, ?)`,
		time.Date(2026, 6, 6, 23, 30, 0, 0, loc).UTC(), now.UTC())

	st, err := s.BookStats(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	dayIs(t, "started", st.Started, "2026-06-06")
	if st.Days != 10 || st.Page != 100 || st.PagesLeft != 300 || st.PagesPerDay != 10 {
		t.Errorf("days %d page %d left %d pace %v", st.Days, st.Page, st.PagesLeft, st.PagesPerDay)
	}
	dayIs(t, "forecast", st.FinishForecast, "2026-07-15") // 300 pages at 10 a day
	if st.MinutesLeft != 300 {                            // 300 pages at 1 min/page
		t.Errorf("minutes left %d", st.MinutesLeft)
	}
	if st.Review != nil || st.DaysAtPace != 0 || st.Finished != nil {
		t.Errorf("reading book shows read/want figures: %+v", st)
	}

	// The Kobo's own estimate wins, and its reading time is reported.
	mustExec(t, s.Store, `INSERT INTO kobo_reading (book_id, status, spent_minutes, remaining_minutes, last_modified) VALUES (2, 'Reading', 95, 410, ?)`, now.UTC())
	st, _ = s.BookStats(ctx, 2)
	if st.MinutesLeft != 410 || st.MinutesSpent != 95 {
		t.Errorf("kobo minutes: left %d spent %d", st.MinutesLeft, st.MinutesSpent)
	}
}

// A read just started has no pace of its own: the forecast uses the recent pace.
func TestBookStatsReadingNoProgressYet(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	now := time.Date(2026, 6, 15, 20, 0, 0, 0, loc)
	s, _ := newService(t, now)
	addBook(t, s, 1, 300, nil)
	logProgress(t, s, 1, time.Date(2026, 6, 6, 21, 0, 0, 0, loc), 0, 0.1, 30)
	logProgress(t, s, 1, time.Date(2026, 6, 10, 21, 0, 0, 0, loc), 0.1, 0.3, 60)
	addBook(t, s, 2, 90, nil)
	mustExec(t, s.Store, `INSERT INTO reading_states (book_id, status, started_at, updated_at) VALUES (2, 'reading', ?, ?)`, now.UTC(), now.UTC())

	st, err := s.BookStats(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if st.Days != 1 || st.Page != 0 || st.PagesLeft != 90 || st.PagesPerDay != 0 {
		t.Errorf("%+v", st)
	}
	dayIs(t, "forecast", st.FinishForecast, "2026-06-25") // 90 pages at 9 a day
}

func TestBookStatsWant(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	now := time.Date(2026, 6, 15, 20, 0, 0, 0, loc)
	s, _ := newService(t, now)
	addBook(t, s, 1, 300, nil)
	logProgress(t, s, 1, time.Date(2026, 6, 6, 21, 0, 0, 0, loc), 0, 0.1, 30)
	logProgress(t, s, 1, time.Date(2026, 6, 10, 21, 0, 0, 0, loc), 0.1, 0.3, 60)
	// No reading_states row at all: Want to read. Pages only from Hardcover.
	addBook(t, s, 3, nil, 700)
	mustExec(t, s.Store, `INSERT INTO hc_books (id, title, slug, pages, fetched_at) VALUES (700, 'Three', 'three', 180, ?)`, now.UTC())
	// A review on Hardcover is not shown before the book is read.
	mustExec(t, s.Store, `INSERT INTO hc_user_books (hc_book_id, user_book_id, status, review, fetched_at) VALUES (700, 1, 'want', 'Early thoughts', ?)`, now.UTC())

	st, err := s.BookStats(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != "want" || st.PageCount != 180 || st.MinutesLeft != 180 || st.DaysAtPace != 20 || st.Progress != nil {
		t.Errorf("%+v", st)
	}
	// Day 1 is today, so 20 days end on 4 July.
	dayIs(t, "finish by", st.FinishForecast, "2026-07-04")
	if st.Review != nil || st.HardcoverSlug != "three" {
		t.Errorf("review %+v slug %q", st.Review, st.HardcoverSlug)
	}

	// Without a recent pace there is no forecast, only the reading time.
	s2, _ := newService(t, now)
	addBook(t, s2, 3, 180, nil)
	st, _ = s2.BookStats(ctx, 3)
	if st.DaysAtPace != 0 || st.FinishForecast != nil || st.MinutesLeft != int(math.Round(180*DefaultMinutesPerPage)) {
		t.Errorf("no pace: %+v", st)
	}
}

func TestBookStatsRead(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	now := time.Date(2026, 6, 15, 20, 0, 0, 0, loc)
	s, _ := newService(t, now)
	addBook(t, s, 4, 420, 800)
	setState(t, s.Store, 4, "read", tp(time.Date(2026, 6, 1, 9, 0, 0, 0, loc)), tp(time.Date(2026, 6, 14, 22, 0, 0, 0, loc)), 4.5)
	mustExec(t, s.Store, `INSERT INTO hc_books (id, title, slug, fetched_at) VALUES (800, 'Four', 'four-book', ?)`, now.UTC())
	mustExec(t, s.Store, `INSERT INTO hc_user_books (hc_book_id, user_book_id, status, review, reviewed_at, review_spoilers, fetched_at)
		VALUES (800, 1, 'read', ?, ?, 1, ?)`, "Loved it.\n\nSecond thought.", time.Date(2026, 6, 14, 23, 30, 0, 0, time.UTC), now.UTC())
	for i, a := range []struct {
		kind    string
		deleted any
	}{{"highlight", nil}, {"note", nil}, {"bookmark", nil}, {"highlight", now.UTC()}} {
		mustExec(t, s.Store, `INSERT INTO annotations (kobo_id, book_id, kind, kobo_json, kobo_modified_at, created_at, updated_at, deleted_at)
			VALUES (?, 4, ?, '{}', ?, ?, ?, ?)`, "k"+string(rune('a'+i)), a.kind, now.UTC(), now.UTC(), now.UTC(), a.deleted)
	}

	st, err := s.BookStats(ctx, 4)
	if err != nil {
		t.Fatal(err)
	}
	dayIs(t, "started", st.Started, "2026-06-01")
	dayIs(t, "finished", st.Finished, "2026-06-14")
	if st.Days != 14 || st.PagesPerDay != 30 || st.Highlights != 2 {
		t.Errorf("days %d pace %v highlights %d", st.Days, st.PagesPerDay, st.Highlights)
	}
	if st.FinishForecast != nil || st.MinutesLeft != 0 || st.Page != 0 {
		t.Errorf("read book shows forecasts: %+v", st)
	}
	if st.Review == nil || st.Review.Text != "Loved it.\n\nSecond thought." || !st.Review.Spoilers {
		t.Fatalf("review %+v", st.Review)
	}
	dayIs(t, "reviewed", st.Review.ReviewedAt, "2026-06-15") // 23:30 UTC is the next day in Vienna

	// A review written here shows while it waits to be sent; once Hardcover
	// has it, Hardcover's (which may be edited there) counts.
	mustExec(t, s.Store, `INSERT INTO own_reviews (book_id, body, state, written_at) VALUES (4, 'Written here.', 'pending', ?)`,
		time.Date(2026, 6, 15, 9, 0, 0, 0, time.UTC))
	if st, err = s.BookStats(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if st.Review == nil || st.Review.Text != "Written here." || st.Review.Spoilers {
		t.Fatalf("waiting review %+v", st.Review)
	}
	mustExec(t, s.Store, `UPDATE own_reviews SET state = 'sent'`)
	if st, err = s.BookStats(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if st.Review == nil || st.Review.Text != "Loved it.\n\nSecond thought." {
		t.Fatalf("sent review %+v", st.Review)
	}
}

func TestBookStatsDNF(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	now := time.Date(2026, 6, 15, 20, 0, 0, 0, loc)
	s, _ := newService(t, now)
	addBook(t, s, 5, 200, nil)
	// Read to 30 % by 5 June (the Kobo's last step), set aside on the 15th.
	mustExec(t, s.Store, `INSERT INTO reading_states (book_id, status, progress, started_at, updated_at) VALUES (5, 'reading', 0.3, ?, ?)`,
		time.Date(2026, 6, 1, 9, 0, 0, 0, loc).UTC(), time.Date(2026, 6, 5, 21, 0, 0, 0, loc).UTC())
	mustExec(t, s.Store, `INSERT INTO reading_log (source, at, book_id, progress_was, progress) VALUES ('library', ?, 5, 0.1, 0.3)`,
		time.Date(2026, 6, 5, 21, 0, 0, 0, loc).UTC())
	mustExec(t, s.Store, `UPDATE reading_states SET status = 'dnf', updated_at = ? WHERE book_id = 5`, now.UTC())

	st, err := s.BookStats(ctx, 5)
	if err != nil {
		t.Fatal(err)
	}
	// From the start to the last progress, not to the day it was set aside.
	if st.Page != 60 || st.Days != 5 || st.PagesPerDay != 12 || st.FinishForecast != nil || st.PagesLeft != 0 {
		t.Errorf("%+v", st)
	}
}

func TestBookStatsMissing(t *testing.T) {
	s, _ := newService(t, time.Now())
	if _, err := s.BookStats(context.Background(), 42); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("err %v, want ErrNoRows", err)
	}
	if _, err := s.Related(context.Background(), 42); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("related err %v, want ErrNoRows", err)
	}
}

func TestRelated(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 20, 0, 0, 0, vienna(t))
	s, _ := newService(t, now)
	mustExec(t, s.Store, `INSERT INTO series (id, name, sort_name) VALUES (1, 'Saga', 'Saga'), (2, 'Other Cycle', 'Other Cycle'), (3, 'Duo', 'Duo');
		INSERT INTO authors (id, name, sort_name) VALUES (1, 'Ann Author', 'Author, Ann'), (2, 'Co Writer', 'Writer, Co')`)
	book := func(id int64, title string, series any, idx any, added int, status string) {
		at := time.Date(2026, 1, added, 0, 0, 0, 0, time.UTC)
		mustExec(t, s.Store, `INSERT INTO books (id, uuid, title, sort_title, series_id, series_index, added_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			id, "u"+title, title, title, series, idx, at, at)
		mustExec(t, s.Store, `INSERT INTO book_authors (book_id, author_id, position) VALUES (?, 1, 0)`, id)
		if status != "" {
			mustExec(t, s.Store, `INSERT INTO reading_states (book_id, status, updated_at) VALUES (?, ?, ?)`, id, status, at)
		}
	}
	// The saga, out of order on purpose.
	book(3, "Saga Three", 1, 3, 3, "")
	book(1, "Saga One", 1, 1, 1, "read")
	book(4, "Saga Four", 1, 4, 4, "")
	book(2, "Saga Two", 1, 2, 2, "reading")
	book(5, "Saga Five", 1, 5, 5, "dnf")
	// The author's other work.
	book(10, "Duo A", 3, 1, 6, "")
	book(11, "Duo B", 3, 2, 7, "")
	book(12, "Cycle A", 2, 1, 8, "")
	book(13, "Cycle B", 2, 2, 9, "read")
	book(14, "Cycle C", 2, 3, 10, "")
	book(20, "Single Old", nil, nil, 11, "")
	book(21, "Single New", nil, nil, 12, "")
	mustExec(t, s.Store, `INSERT INTO book_authors (book_id, author_id, position) VALUES (2, 2, 1)`) // a second author does not change who is "the author"

	rel, err := s.Related(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if rel.Series == nil || rel.Series.Name != "Saga" || rel.Series.Position != 2 {
		t.Fatalf("series %+v", rel.Series)
	}
	var order []int64
	for _, b := range rel.Series.Books {
		order = append(order, b.ID)
	}
	if want := []int64{1, 2, 3, 4, 5}; !equalIDs(order, want) {
		t.Errorf("series order %v, want %v", order, want)
	}
	if rel.Series.UpNextID != 3 {
		t.Errorf("up next %d, want 3", rel.Series.UpNextID)
	}

	a := rel.Author
	if a == nil || a.ID != 1 || a.Name != "Ann Author" || a.BookCount != 12 {
		t.Fatalf("author %+v", a)
	}
	var names []string
	for _, g := range a.Groups {
		names = append(names, g.Name)
	}
	// The saga is left out; biggest series first, then single books, newest first.
	if want := []string{"Other Cycle", "Duo", "Single New", "Single Old"}; !equalStrings(names, want) {
		t.Errorf("groups %v, want %v", names, want)
	}
	if g := a.Groups[0]; g.SeriesID != 2 || len(g.Books) != 3 || g.Books[0].ID != 12 || g.Books[2].ID != 14 {
		t.Errorf("cycle group %+v", g)
	}
	if a.Groups[2].SeriesID != 0 || len(a.Groups[2].Books) != 1 {
		t.Errorf("single group %+v", a.Groups[2])
	}

	// Nothing read yet in a series: no "up next". A book outside a series has no series row.
	rel, err = s.Related(ctx, 12)
	if err != nil {
		t.Fatal(err)
	}
	if rel.Series == nil || rel.Series.UpNextID != 14 { // Cycle B is read, so C is next
		t.Errorf("cycle up next %+v", rel.Series)
	}
	rel, _ = s.Related(ctx, 10)
	if rel.Series.UpNextID != 0 {
		t.Errorf("duo up next %d, want none", rel.Series.UpNextID)
	}
	rel, _ = s.Related(ctx, 20)
	if rel.Series != nil {
		t.Errorf("standalone has a series row")
	}
}

// An author whose only other books are in this book's series has no "more by" block.
func TestRelatedNothingElseByAuthor(t *testing.T) {
	now := time.Date(2026, 6, 15, 20, 0, 0, 0, vienna(t))
	s, _ := newService(t, now)
	mustExec(t, s.Store, `INSERT INTO series (id, name, sort_name) VALUES (1, 'Saga', 'Saga');
		INSERT INTO authors (id, name, sort_name) VALUES (1, 'Ann', 'Ann')`)
	for i := int64(1); i <= 2; i++ {
		at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		mustExec(t, s.Store, `INSERT INTO books (id, uuid, title, sort_title, series_id, series_index, added_at, updated_at) VALUES (?, ?, 'T', 'T', 1, ?, ?, ?)`, i, "u"+string(rune('a'+i)), i, at, at)
		mustExec(t, s.Store, `INSERT INTO book_authors (book_id, author_id) VALUES (?, 1)`, i)
	}
	rel, err := s.Related(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if rel.Author != nil || rel.Series == nil || len(rel.Series.Books) != 2 {
		t.Errorf("%+v", rel)
	}
}

// More than eight groups are cut to eight.
func TestRelatedCapsGroups(t *testing.T) {
	now := time.Date(2026, 6, 15, 20, 0, 0, 0, vienna(t))
	s, _ := newService(t, now)
	mustExec(t, s.Store, `INSERT INTO authors (id, name, sort_name) VALUES (1, 'Ann', 'Ann')`)
	for i := int64(1); i <= 12; i++ {
		at := time.Date(2026, 1, int(i), 0, 0, 0, 0, time.UTC)
		mustExec(t, s.Store, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (?, ?, 'T', 'T', ?, ?)`, i, "u"+string(rune('a'+i)), at, at)
		mustExec(t, s.Store, `INSERT INTO book_authors (book_id, author_id) VALUES (?, 1)`, i)
	}
	rel, err := s.Related(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if rel.Author == nil || len(rel.Author.Groups) != maxGroups || rel.Author.BookCount != 12 || rel.Author.Groups[0].Books[0].ID != 12 {
		t.Errorf("%+v", rel.Author)
	}
}

func equalIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// While progress taken over from Hardcover is shown (progress_seed), the Kobo
// is behind it and its time left belongs to the lower position: Now reading
// shows none and the book page its pages estimate. Afterwards the Kobo's counts.
func TestMinutesLeftWhileSeeded(t *testing.T) {
	ctx := context.Background()
	loc := vienna(t)
	now := time.Date(2026, 6, 15, 20, 0, 0, 0, loc)
	s, _ := newService(t, now)
	addBook(t, s, 1, 300, nil) // gives the habits: 1 min/page
	logProgress(t, s, 1, time.Date(2026, 6, 6, 21, 0, 0, 0, loc), 0, 0.1, 30)
	logProgress(t, s, 1, time.Date(2026, 6, 10, 21, 0, 0, 0, loc), 0.1, 0.3, 60)
	addBook(t, s, 2, 400, nil)
	mustExec(t, s.Store, `INSERT INTO reading_states (book_id, status, progress, progress_seed, progress_seeded_at, started_at, updated_at)
		VALUES (2, 'reading', 0.6, 0.6, ?1, ?1, ?1)`, now.UTC())
	mustExec(t, s.Store, `INSERT INTO kobo_reading (book_id, status, progress_percent, spent_minutes, remaining_minutes, last_modified)
		VALUES (2, 'Reading', 2, 5, 600, ?)`, now.UTC())

	widget := func() *int {
		t.Helper()
		reads, err := s.CurrentReads(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range reads {
			if c.BookID == 2 {
				return c.MinutesLeft
			}
		}
		t.Fatal("book 2 is not a current read")
		return nil
	}
	page := func() BookStats {
		t.Helper()
		st, err := s.BookStats(ctx, 2)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}

	if m := widget(); m != nil {
		t.Errorf("Now reading, seeded: %d minutes left, want none", *m)
	}
	if st := page(); st.MinutesLeft != 160 || st.MinutesSpent != 5 { // 160 pages at 1 min/page
		t.Errorf("book page, seeded: left %d spent %d, want 160 and 5", st.MinutesLeft, st.MinutesSpent)
	}

	mustExec(t, s.Store, `UPDATE reading_states SET progress_seed = NULL WHERE book_id = 2`)
	if m := widget(); m == nil || *m != 600 {
		t.Errorf("Now reading, seed gone: minutes left %v, want 600", m)
	}
	if st := page(); st.MinutesLeft != 600 {
		t.Errorf("book page, seed gone: %d minutes left, want 600", st.MinutesLeft)
	}
}
