package kobo

// Kobo reading updates (pass-2 review BS-28, BS-29, BS-30).

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func readingEntry(uuid, status string, pct float64, minutes int64, at time.Time) string {
	ts := at.UTC().Format(time.RFC3339)
	return fmt.Sprintf(`{"EntitlementId":%q,"LastModified":%q,
		"StatusInfo":{"Status":%q,"LastModified":%q},
		"Statistics":{"SpentReadingMinutes":%d,"LastModified":%q},
		"CurrentBookmark":{"ProgressPercent":%v,"LastModified":%q}}`, uuid, ts, status, ts, minutes, ts, pct, ts)
}

func (e *env) loggedMinutes(bookID int64) int64 {
	e.t.Helper()
	var n int64
	if err := e.st.R.QueryRowContext(e.ctx, "SELECT COALESCE(SUM(minutes), 0) FROM reading_log WHERE book_id = ?", bookID).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// BS-28: the second entry of one request for the same book sees what the
// first one did. With the book as loaded before the request, a book started
// and then marked unread stayed at reading: the second entry still found it
// unread and had nothing to change.
func TestReadingSeveralEntriesOneRequest(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha"})
	dev := e.device("Libra")
	t1 := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	putState(t, e, dev, a.UUID, `{"ReadingStates":[`+readingEntry(a.UUID, "Reading", 40, 10, t1)+`,`+
		readingEntry(a.UUID, "ReadyToRead", 0, 10, t1.Add(time.Minute))+`]}`)
	if st, _ := e.libraryReading(a.ID); st != "want" {
		t.Fatalf("library %q, want want", st)
	}
	if calls := e.readingCalls(); len(calls) != 1 {
		t.Fatalf("ReadingChanged %v, want one call", calls)
	}
}

// BS-29: a report that waits for the database while another Kobo's newer
// report is written must still lose the time check. The stored state was
// read before the wait, so the older report used to overwrite the newer one.
func TestReadingConcurrentOlderReportLoses(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha"})
	libra, clara := e.device("Libra"), e.device("Clara")
	base := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	putState(t, e, libra, a.UUID, `{"ReadingStates":[`+readingEntry(a.UUID, "Reading", 10, 5, base)+`]}`)

	// Clara's user agent is stored now: its report must not wait there.
	other := e.addBook(bookSpec{Title: "Other"})
	putState(t, e, clara, other.UUID, `{"ReadingStates":[`+readingEntry(other.UUID, "Reading", 10, 5, base)+`]}`)

	// Another writer holds the database while the older report comes in.
	tx, err := e.st.W.BeginTx(e.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	newer := base.Add(2 * time.Hour)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		putState(t, e, clara, a.UUID, `{"ReadingStates":[`+readingEntry(a.UUID, "Reading", 30, 15, base.Add(time.Hour))+`]}`)
	}()
	time.Sleep(200 * time.Millisecond) // the older report is waiting now
	if _, err := tx.ExecContext(e.ctx, `UPDATE kobo_reading SET device_id = ?, progress_percent = 60, last_modified = ? WHERE book_id = ?`,
		libra.ID, newer.UTC(), a.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()

	kr, err := koboReadingOf(e.ctx, e.st.R, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !kr.LastModified.Equal(newer) || kr.ProgressPercent == nil || *kr.ProgressPercent != 60 {
		t.Fatalf("stored %v at %v, want 60%% at %v: the older report won", kr.ProgressPercent, kr.LastModified, newer)
	}
	if _, p := e.libraryReading(a.ID); !p.Valid || p.Float64 != 0.1 {
		t.Fatalf("library progress %v, want 0.1 (the older report changes nothing)", p)
	}
}

// BS-30: each Kobo has its own running total of reading minutes. A step is
// the difference to that Kobo's own last total, never to another Kobo's.
func TestReadingMinutesPerKobo(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha"})
	libra, clara := e.device("Libra"), e.device("Clara")
	at := time.Now().Add(-5 * time.Hour).Truncate(time.Second)
	step := func(dev Device, pct float64, minutes int64, want int64) {
		t.Helper()
		at = at.Add(10 * time.Minute)
		putState(t, e, dev, a.UUID, `{"ReadingStates":[`+readingEntry(a.UUID, "Reading", pct, minutes, at)+`]}`)
		if got := e.loggedMinutes(a.ID); got != want {
			t.Fatalf("after %s at %d minutes: %d minutes logged, want %d", dev.Name, minutes, got, want)
		}
	}
	step(libra, 10, 100, 0) // first report: time from before, no day
	step(libra, 12, 110, 10)
	step(clara, 14, 20, 10) // Clara's first report
	step(clara, 16, 30, 20)
	step(libra, 18, 115, 25) // back on the Libra: 5 more, not 85
	step(clara, 20, 32, 27)
	step(clara, 21, 5, 27) // reset on the Clara: the new start
	step(clara, 22, 9, 31)

	// A removed Kobo's totals go: a new Kobo that gets its id starts afresh.
	if err := e.svc.DeleteDevice(e.ctx, clara.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.st.R.QueryRowContext(e.ctx, "SELECT COUNT(*) FROM kobo_device_minutes WHERE device_key = ?", clara.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d minute totals left for a removed Kobo", n)
	}
	step(libra, 23, 120, 36)
}

// BS-30: a report without reading minutes says nothing about them. The total
// kept from another Kobo's report must not count as this Kobo's.
func TestReadingMinutesMissingFromReport(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha"})
	libra, clara := e.device("Libra"), e.device("Clara")
	at := time.Now().Add(-5 * time.Hour).Truncate(time.Second)
	send := func(dev Device, entry func(ts time.Time) string, want int64) {
		t.Helper()
		at = at.Add(10 * time.Minute)
		putState(t, e, dev, a.UUID, `{"ReadingStates":[`+entry(at)+`]}`)
		if got := e.loggedMinutes(a.ID); got != want {
			t.Fatalf("after %s: %d minutes logged, want %d", dev.Name, got, want)
		}
	}
	minutes := func(pct float64, n int64) func(time.Time) string {
		return func(ts time.Time) string { return readingEntry(a.UUID, "Reading", pct, n, ts) }
	}
	send(clara, minutes(5, 20), 0)
	send(libra, minutes(10, 100), 0)
	send(clara, func(ts time.Time) string {
		s := ts.UTC().Format(time.RFC3339)
		return fmt.Sprintf(`{"EntitlementId":%q,"LastModified":%q,"CurrentBookmark":{"ProgressPercent":12,"LastModified":%q}}`, a.UUID, s, s)
	}, 0)
	send(clara, minutes(14, 25), 5) // 20 to 25 on the Clara
}
