package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

type readingRow struct {
	Status            string
	Progress, Rating  sql.NullFloat64
	Started, Finished sql.NullTime
}

func readingOf(t *testing.T, s *Store, id int64) readingRow {
	t.Helper()
	var r readingRow
	err := s.R.QueryRowContext(context.Background(), `SELECT status, progress, rating, started_at, finished_at
		FROM reading_states WHERE book_id = ?`, id).Scan(&r.Status, &r.Progress, &r.Rating, &r.Started, &r.Finished)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func readingStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s := openTest(t)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, hardcover_id, added_at, updated_at) VALUES
		(1, 'u1', 'Local', 'Local', NULL, ?1, ?1), (2, 'u2', 'Linked', 'Linked', 42, ?1, ?1)`, at); err != nil {
		t.Fatal(err)
	}
	return s
}

// Giving up on a book that was never started here leaves the start date
// empty instead of making up today (it would be sent to Hardcover too).
func TestReadingStateDNFMakesUpNoStart(t *testing.T) {
	s := readingStore(t)
	ctx := context.Background()
	t1 := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	dnf, reading := "dnf", "reading"

	upd := func(u ReadingUpdate, at time.Time) readingRow {
		t.Helper()
		if err := s.UpdateReadingState(ctx, 1, u, at); err != nil {
			t.Fatal(err)
		}
		return readingOf(t, s, 1)
	}
	if r := upd(ReadingUpdate{Status: &dnf}, t1); r.Status != "dnf" || r.Started.Valid || r.Finished.Valid {
		t.Fatalf("want to read -> dnf: %+v, want no dates", r)
	}
	var n int
	if err := s.R.QueryRowContext(ctx, `SELECT count(*) FROM reading_changes
		WHERE book_id = 1 AND field IN ('started', 'finished')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d date changes recorded for the sync (err %v), want none", n, err)
	}
	// Picking it up afterwards does start it.
	if r := upd(ReadingUpdate{Status: &reading}, t1.Add(time.Hour)); !r.Started.Time.Equal(t1.Add(time.Hour)) {
		t.Fatalf("dnf -> reading: %+v, want started then", r)
	}
}

// Status changes keep the reading state consistent: reading starts the
// clock, read finishes it, reading a finished book again starts over, dnf
// stops without finishing, want clears it all; progress on a book you want
// to read starts it; progress and rating are clamped, ratings go in half
// steps and 0 clears them; the same status again changes nothing.
func TestReadingStateTransitions(t *testing.T) {
	s := readingStore(t)
	ctx := context.Background()
	t1 := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	t2, t3, t4, t5 := t1.Add(time.Hour), t1.Add(2*time.Hour), t1.Add(3*time.Hour), t1.Add(4*time.Hour)
	str := func(v string) *string { return &v }
	num := func(v float64) *float64 { return &v }
	upd := func(u ReadingUpdate, at time.Time) readingRow {
		t.Helper()
		if err := s.UpdateReadingState(ctx, 1, u, at); err != nil {
			t.Fatal(err)
		}
		return readingOf(t, s, 1)
	}

	if r := upd(ReadingUpdate{Progress: num(0)}, t1); r.Status != "want" || r.Started.Valid || r.Progress.Float64 != 0 {
		t.Fatalf("progress 0 does not start reading: %+v", r)
	}
	if r := upd(ReadingUpdate{Progress: num(0.25)}, t1); r.Status != "reading" || !r.Started.Time.Equal(t1) || r.Progress.Float64 != 0.25 {
		t.Fatalf("progress on a book you want to read starts reading it: %+v", r)
	}
	r := upd(ReadingUpdate{Status: str("reading")}, t1)
	if r.Status != "reading" || !r.Started.Time.Equal(t1) || r.Finished.Valid {
		t.Fatalf("reading: %+v", r)
	}
	if r = upd(ReadingUpdate{Status: str("reading")}, t2); !r.Started.Time.Equal(t1) {
		t.Fatalf("reading again while reading keeps the start: %+v", r)
	}
	if r = upd(ReadingUpdate{Progress: num(1.7)}, t2); r.Progress.Float64 != 1 || r.Status != "reading" {
		t.Fatalf("progress above 1: %+v", r)
	}
	if r = upd(ReadingUpdate{Progress: num(-0.3)}, t2); r.Progress.Float64 != 0 {
		t.Fatalf("progress below 0: %+v", r)
	}
	// Marking it read sets 100 %, even when a lower progress comes with it (owner, 2026-12-17).
	r = upd(ReadingUpdate{Status: str("read"), Progress: num(0.4)}, t3)
	if r.Status != "read" || !r.Finished.Time.Equal(t3) || !r.Started.Time.Equal(t1) || !r.Progress.Valid || r.Progress.Float64 != 1 {
		t.Fatalf("read: %+v", r)
	}
	if r = upd(ReadingUpdate{Progress: num(0.7)}, t3); r.Status != "read" || r.Progress.Float64 != 1 {
		t.Fatalf("progress on a read book: %+v, want read at 100 %%", r)
	}
	r = upd(ReadingUpdate{Status: str("reading")}, t4)
	if r.Status != "reading" || r.Progress.Valid || !r.Started.Time.Equal(t4) || r.Finished.Valid {
		t.Fatalf("reading a finished book again starts over: %+v", r)
	}
	upd(ReadingUpdate{Progress: num(0.5)}, t4)
	r = upd(ReadingUpdate{Status: str("dnf")}, t5)
	if r.Status != "dnf" || !r.Started.Time.Equal(t4) || r.Finished.Valid || r.Progress.Float64 != 0.5 {
		t.Fatalf("dnf keeps start and progress, no finish: %+v", r)
	}

	for _, tc := range []struct{ in, want float64 }{
		{7, 5}, {4.24, 4}, {4.26, 4.5}, {0.5, 0.5}, {2.75, 3},
	} {
		if r = upd(ReadingUpdate{Rating: num(tc.in)}, t5); !r.Rating.Valid || r.Rating.Float64 != tc.want {
			t.Errorf("rating %v stored as %+v, want %v", tc.in, r.Rating, tc.want)
		}
	}
	for _, in := range []float64{0, -1, 0.2} {
		upd(ReadingUpdate{Rating: num(4)}, t5)
		if r = upd(ReadingUpdate{Rating: num(in)}, t5); r.Rating.Valid {
			t.Errorf("rating %v should clear it, got %+v", in, r.Rating)
		}
	}
	if r = upd(ReadingUpdate{}, t5); r.Status != "dnf" || r.Progress.Float64 != 0.5 {
		t.Fatalf("an empty update changes nothing: %+v", r)
	}
	// Back to want to read clears progress and both dates; rating 0 clears the rating.
	upd(ReadingUpdate{Status: str("read"), Rating: num(4)}, t5)
	if r = upd(ReadingUpdate{Status: str("want"), Rating: num(0)}, t5); r.Status != "want" || r.Progress.Valid || r.Rating.Valid || r.Started.Valid || r.Finished.Valid {
		t.Fatalf("want: %+v", r)
	}
	if err := s.UpdateReadingState(ctx, 99, ReadingUpdate{Progress: num(0.5)}, t5); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing book: %v", err)
	}
}

func changesOf(t *testing.T, s *Store, book int64) map[string]time.Time {
	t.Helper()
	rows, err := s.R.QueryContext(context.Background(), `SELECT field, changed_at FROM reading_changes WHERE book_id = ?`, book)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var f string
		var at time.Time
		if err := rows.Scan(&f, &at); err != nil {
			t.Fatal(err)
		}
		out[f] = at
	}
	return out
}

type queueRow struct {
	Queued, Next time.Time
	Attempts     int
}

func queueOf(t *testing.T, s *Store, book int64) (queueRow, bool) {
	t.Helper()
	var q queueRow
	err := s.R.QueryRowContext(context.Background(), `SELECT queued_at, next_at, attempts FROM hc_sync_queue WHERE book_id = ?`, book).
		Scan(&q.Queued, &q.Next, &q.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return q, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return q, true
}

// The reading_states triggers record when each field last changed (only
// fields that really changed, at the change's time) and queue only books
// linked to Hardcover for the sync, resetting the retry state.
func TestReadingChangeTriggers(t *testing.T) {
	s := readingStore(t)
	ctx := context.Background()
	t1 := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	t2, t3, t4 := t1.Add(time.Hour), t1.Add(2*time.Hour), t1.Add(3*time.Hour)
	str := func(v string) *string { return &v }
	num := func(v float64) *float64 { return &v }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	for _, id := range []int64{1, 2} {
		must(s.UpdateReadingState(ctx, id, ReadingUpdate{Status: str("reading")}, t1))
	}
	c := changesOf(t, s, 1)
	if len(c) != 2 || !c["status"].Equal(t1) || !c["started"].Equal(t1) {
		t.Fatalf("first change: %v (want status and started at %v)", c, t1)
	}
	if _, ok := queueOf(t, s, 1); ok {
		t.Fatal("a book not linked to Hardcover was queued for the sync")
	}
	q, ok := queueOf(t, s, 2)
	if !ok || !q.Queued.Equal(t1) || !q.Next.Equal(t1) || q.Attempts != 0 {
		t.Fatalf("linked book queue: %+v %v", q, ok)
	}

	must(s.UpdateReadingState(ctx, 1, ReadingUpdate{Rating: num(4)}, t2))
	c = changesOf(t, s, 1)
	if !c["rating"].Equal(t2) || !c["status"].Equal(t1) || !c["started"].Equal(t1) {
		t.Fatalf("rating change: %v", c)
	}
	// The same values again: nothing changed, nothing recorded.
	must(s.UpdateReadingState(ctx, 1, ReadingUpdate{Rating: num(4), Status: str("reading")}, t3))
	if c = changesOf(t, s, 1); !c["rating"].Equal(t2) || !c["status"].Equal(t1) {
		t.Fatalf("no-op update recorded a change: %v", c)
	}

	// A failed push waits with a later next_at; a new edit queues it again now.
	if _, err := s.W.ExecContext(ctx, `UPDATE hc_sync_queue SET attempts = 3, next_at = ? WHERE book_id = 2`, t4.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	must(s.UpdateReadingState(ctx, 2, ReadingUpdate{Status: str("read")}, t4))
	q, _ = queueOf(t, s, 2)
	if !q.Queued.Equal(t4) || !q.Next.Equal(t4) || q.Attempts != 0 {
		t.Fatalf("requeued: %+v", q)
	}
	c = changesOf(t, s, 2)
	if !c["status"].Equal(t4) || !c["progress"].Equal(t4) || !c["finished"].Equal(t4) || !c["started"].Equal(t1) {
		t.Fatalf("finishing records status, progress and finish: %v", c)
	}
	// The same edit again does not touch the queue.
	if _, err := s.W.ExecContext(ctx, `UPDATE hc_sync_queue SET attempts = 2 WHERE book_id = 2`); err != nil {
		t.Fatal(err)
	}
	must(s.UpdateReadingState(ctx, 2, ReadingUpdate{Status: str("read")}, t4.Add(time.Minute)))
	if q, _ = queueOf(t, s, 2); q.Attempts != 2 || !q.Queued.Equal(t4) {
		t.Fatalf("a no-op edit requeued the book: %+v", q)
	}
}

// A book newly linked to Hardcover is queued once to be compared.
func TestLinkingQueuesBook(t *testing.T) {
	s := readingStore(t)
	ctx := context.Background()
	if _, err := s.W.ExecContext(ctx, `UPDATE books SET hardcover_id = 7 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, ok := queueOf(t, s, 1); !ok {
		t.Fatal("linking did not queue the book")
	}
	if _, err := s.W.ExecContext(ctx, `UPDATE books SET title = 'Renamed' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if _, ok := queueOf(t, s, 2); ok {
		t.Fatal("an edit that is not a link queued the book")
	}
	var n int
	s.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM hc_sync_queue`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d queued books, want 1", n)
	}
}

// Reading history: a Kobo report with a higher progress than the one before
// writes a reading_log row with the step (from and to) at the report's
// time. The first report, going back, and progress changed in the library
// (marking a book read) write none. After going back, the step starts at the
// furthest point logged: pages count once (owner, 2026-12-19).
func TestReadingLogTrigger(t *testing.T) {
	s := readingStore(t)
	ctx := context.Background()
	t1 := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	reading := "reading"
	for i, p := range []float64{5, 10, 20, 50, 30, 60} {
		i-- // the first step, 5 to 10, is a look into a book not being read: no pages (looks.go)
		if i == 1 {
			if err := s.UpdateReadingState(ctx, 1, ReadingUpdate{Status: &reading}, t1.Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.W.ExecContext(ctx, `INSERT INTO kobo_reading (book_id, status, progress_percent, last_modified) VALUES (1, 'Reading', ?, ?)
			ON CONFLICT (book_id) DO UPDATE SET progress_percent = excluded.progress_percent, last_modified = excluded.last_modified`,
			p, t1.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	read := "read"
	if err := s.UpdateReadingState(ctx, 1, ReadingUpdate{Status: &read}, t1.Add(9*time.Hour)); err != nil {
		t.Fatal(err)
	}
	rows, err := s.R.QueryContext(ctx, `SELECT source, at, book_id, progress_was, progress FROM reading_log ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type step struct {
		at        time.Time
		was, prog float64
	}
	var got []step
	for rows.Next() {
		var src string
		var st step
		var book int64
		if err := rows.Scan(&src, &st.at, &book, &st.was, &st.prog); err != nil {
			t.Fatal(err)
		}
		if src != "library" || book != 1 {
			t.Fatalf("row source %q book %d", src, book)
		}
		got = append(got, st)
	}
	want := []step{{t1.Add(time.Hour), 0.1, 0.2}, {t1.Add(2 * time.Hour), 0.2, 0.5}, {t1.Add(4 * time.Hour), 0.5, 0.6}}
	if len(got) != len(want) {
		t.Fatalf("log %+v, want %+v", got, want)
	}
	for i := range want {
		if !got[i].at.Equal(want[i].at) || got[i].was != want[i].was || got[i].prog != want[i].prog {
			t.Errorf("step %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}

// A start time given with "reading" is used for a first read and a reread,
// unless it lies in the future; a start date that is there stays.
func TestReadingStartedAt(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	old := now.AddDate(0, -1, 0)
	early, future := now.Add(-14*time.Hour), now.Add(time.Hour)
	for _, c := range []struct {
		name   string
		before []string // statuses the book had a month ago
		at     *time.Time
		want   time.Time
	}{
		{"first read", nil, &early, early},
		{"no time", nil, nil, now},
		{"future", nil, &future, now},
		{"read again", []string{"reading", "read"}, &early, early},
		{"back from dnf", []string{"reading", "dnf"}, &early, old},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := readingStore(t)
			for _, st := range c.before {
				if err := s.UpdateReadingState(ctx, 1, ReadingUpdate{Status: &st}, old); err != nil {
					t.Fatal(err)
				}
			}
			reading := "reading"
			if err := s.UpdateReadingState(ctx, 1, ReadingUpdate{Status: &reading, StartedAt: c.at}, now); err != nil {
				t.Fatal(err)
			}
			if r := readingOf(t, s, 1); !r.Started.Time.Equal(c.want) {
				t.Errorf("started %v, want %v", r.Started.Time, c.want)
			}
		})
	}
}

// A finish time given with "read" is used, unless it lies in the future or
// before the start.
func TestReadingFinishedAt(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	start := now.AddDate(0, 0, -5)
	read, reading := "read", "reading"
	for _, c := range []struct {
		name        string
		started     bool
		at          time.Time
		start, want time.Time
	}{
		{"earlier today", true, now.Add(-3 * time.Hour), start, now.Add(-3 * time.Hour)},
		{"future", true, now.Add(time.Hour), start, now},
		{"before the start", true, start.Add(-time.Hour), start, start},
		{"never started here", false, now.Add(-48 * time.Hour), now.Add(-48 * time.Hour), now.Add(-48 * time.Hour)},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := readingStore(t)
			if c.started {
				if err := s.UpdateReadingState(ctx, 1, ReadingUpdate{Status: &reading}, start); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.UpdateReadingState(ctx, 1, ReadingUpdate{Status: &read, FinishedAt: &c.at}, now); err != nil {
				t.Fatal(err)
			}
			r := readingOf(t, s, 1)
			if !r.Finished.Time.Equal(c.want) || !r.Started.Time.Equal(c.start) {
				t.Fatalf("started %v finished %v, want %v and %v", r.Started.Time, r.Finished.Time, c.start, c.want)
			}
		})
	}
}
