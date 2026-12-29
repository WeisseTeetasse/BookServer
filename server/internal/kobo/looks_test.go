package kobo

// Looks: a book opened on the Kobo is not being read yet (owner, 2026-12-22).

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"bookserver/internal/review"
	"bookserver/internal/store"
)

// lookDay is a time of day in December 2026, local: looks go by local days.
func lookDay(day, hour, min int) time.Time {
	return time.Date(2026, 12, day, hour, min, 0, 0, time.Local)
}

// newLooker is a book of 300 pages in the library, and on a Kobo, since
// 1 December.
func newLooker(t *testing.T) *rereader {
	t.Helper()
	r := newRereader(t)
	r.exec("UPDATE books SET added_at = ?, page_count = 300", lookDay(1, 0, 0).UTC())
	r.exec("UPDATE kobo_devices SET created_at = ?", lookDay(1, 0, 0).UTC())
	return r
}

func (r *rereader) sendAt(at time.Time, rep report) {
	r.t.Helper()
	r.at = at
	putState(r.t, r.env, r.dev, r.b.UUID, rep.body(r.b.UUID, at))
}

// open is a report of a book open at percent, with the Kobo's running total.
func open(percent string, spent int) report {
	return report{status: "Reading", started: 1, percent: percent, spent: spent}
}

// readingLog is what the stats count for the book: "<local day> <minutes> min"
// and "<local day> <from>-<to> pages", an estimate with a "~".
func (r *rereader) readingLog() []string {
	r.t.Helper()
	rows, err := r.st.R.QueryContext(r.ctx, "SELECT at, minutes, progress_was, progress, estimated FROM reading_log WHERE book_id = ? ORDER BY at, id", r.b.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	minutes, out := map[string]int64{}, []string{}
	for rows.Next() {
		var at time.Time
		var m sql.NullInt64
		var was, to sql.NullFloat64
		var est bool
		if err := rows.Scan(&at, &m, &was, &to, &est); err != nil {
			r.t.Fatal(err)
		}
		day := store.LookDayOf(at)[8:]
		if m.Valid {
			minutes[day] += m.Int64
		}
		if to.Valid {
			out = append(out, fmt.Sprintf("%s %s%.0f-%.0f pages", day, map[bool]string{true: "~"}[est], was.Float64*300, to.Float64*300))
		}
	}
	for day, m := range minutes {
		out = append(out, fmt.Sprintf("%s %d min", day, m))
	}
	slices.Sort(out)
	return out
}

func (r *rereader) expectLog(label string, want ...string) {
	r.t.Helper()
	slices.Sort(want)
	if got := r.readingLog(); !slices.Equal(got, want) {
		r.t.Errorf("%s: counted %q, want %q", label, got, want)
	}
}

func (r *rereader) expectStarted(want time.Time) {
	r.t.Helper()
	if at := r.startedAt(r.b.ID); !at.Valid || !at.Time.Equal(want) {
		r.t.Errorf("started %v, want %v", at.Time.Local(), want)
	}
}

// Short looks on several days change nothing and count nowhere. The first day
// with five minutes in it is the day the book was started, and all of that
// day counts.
func TestLooksIntoABookToRead(t *testing.T) {
	r := newLooker(t)
	before := r.counts()
	r.sendAt(lookDay(10, 15, 0), open("2", 4))
	r.sendAt(lookDay(11, 15, 0), open("3", 8))
	r.sendAt(lookDay(12, 15, 0), open("4", 12))
	if st, p := r.libraryReading(r.b.ID); st != "want" || p.Valid {
		t.Errorf("after four minutes on three days: library %q at %v, want want", st, p)
	}
	r.expectLog("looks")
	if got := r.counts(); got != before {
		t.Errorf("events, pushes, review items after looks: %v, want %v", got, before)
	}

	r.sendAt(lookDay(12, 15, 30), open("5", 13))
	r.expect("five minutes in a day", "reading", 0.05, "Reading", 5.0, nil, nil)
	r.expectStarted(lookDay(12, 14, 56))
	r.expectLog("started", "12 5 min", "12 9-15 pages")
	if n := len(r.readingCalls()) - before[1]; n != 1 {
		t.Errorf("%d pushes to Hardcover, want 1", n)
	}

	r.sendAt(lookDay(12, 16, 0), open("10", 33))
	r.expectLog("reading on", "12 25 min", "12 9-15 pages", "12 15-30 pages")
}

// A Kobo first reports a new book after some minutes in it: they count.
func TestFirstReportWithEnoughMinutes(t *testing.T) {
	r := newLooker(t)
	r.sendAt(lookDay(10, 21, 23), open("2", 9))
	r.expect("nine minutes", "reading", 0.02, "Reading", 2.0, nil, nil)
	r.expectStarted(lookDay(10, 21, 14))
	r.expectLog("nine minutes", "10 9 min", "10 0-6 pages")
}

// The first total of a Kobo that had the book before is more than the day can
// hold. The book is being read, but on which days nobody knows.
func TestFirstReportWithATotalFromBefore(t *testing.T) {
	r := newLooker(t)
	r.sendAt(lookDay(10, 2, 0), open("40", 600))
	r.expect("ten hours at two in the morning", "reading", 0.4, "Reading", 40.0, nil, nil)
	if n := r.loggedMinutes(r.b.ID); n != 0 {
		t.Errorf("%d minutes counted, want 0", n)
	}
}

// A new book read past midnight before the Kobo first reports it: the evening
// counts, on the day of the report, and the book was begun when it was opened.
// What cannot have been read since the book was sent to the Kobo, or in a day,
// stays out.
func TestFirstReportPastMidnight(t *testing.T) {
	for _, tc := range []struct {
		name         string
		sent, opened time.Time
		confirmed    bool // a later sync confirmed the book
		at           time.Time
		spent        int
		started      time.Time
		log          []string
	}{
		{"first evening", lookDay(9, 18, 0), lookDay(9, 23, 30), false, lookDay(10, 0, 20), 50,
			lookDay(9, 23, 30), []string{"10 50 min", "10 0-30 pages"}},
		{"on the Kobo for days", lookDay(3, 18, 0), lookDay(9, 23, 30), true, lookDay(10, 0, 20), 50,
			lookDay(9, 23, 30), []string{"10 50 min", "10 0-30 pages"}},
		{"days without a sync", lookDay(5, 18, 0), lookDay(7, 20, 0), true, lookDay(10, 0, 20), 300,
			lookDay(7, 20, 0), []string{"10 300 min", "10 0-30 pages"}},
		{"longer than it was on the Kobo", lookDay(9, 23, 0), lookDay(9, 23, 30), true, lookDay(10, 0, 20), 100,
			lookDay(9, 23, 30), nil},
		{"longer than a day", lookDay(3, 18, 0), lookDay(9, 23, 30), true, lookDay(10, 0, 20), 1500,
			lookDay(9, 23, 30), nil},
		{"opened days before, read in one day", lookDay(3, 18, 0), lookDay(7, 20, 0), true, lookDay(10, 21, 0), 50,
			lookDay(10, 20, 10), []string{"10 50 min", "10 0-30 pages"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLooker(t)
			if tc.confirmed {
				r.exec(`INSERT INTO kobo_device_books (device_id, book_uuid, version, synced_at) VALUES (?, ?, '', ?)`,
					r.dev.ID, r.b.UUID, tc.sent.UTC())
				r.exec("DELETE FROM kobo_sync_pending")
			} else {
				r.exec("UPDATE kobo_sync_pending SET sent_at = ? WHERE kind = 'book'", tc.sent.UTC())
			}
			ts := func(at time.Time) string { return at.UTC().Format(time.RFC3339) }
			putState(t, r.env, r.dev, r.b.UUID, fmt.Sprintf(`{"ReadingStates":[{"EntitlementId":%q,"LastModified":%q,
				"StatusInfo":{"Status":"Reading","LastModified":%q,"TimesStartedReading":1},
				"Statistics":{"SpentReadingMinutes":%d,"LastModified":%[2]q},
				"CurrentBookmark":{"ProgressPercent":10,"LastModified":%[2]q}}]}`, r.b.UUID, ts(tc.at), ts(tc.opened), tc.spent))
			r.expect("first report", "reading", 0.1, "Reading", 10.0, nil, nil)
			r.expectStarted(tc.started)
			r.expectLog("first report", tc.log...)
		})
	}
}

// Leafing through a book moves the position further than anybody reads in the
// time: what counts is what the minutes allow, from where the day began.
func TestJumpWhileLooking(t *testing.T) {
	r := newLooker(t)
	r.sendAt(lookDay(10, 15, 0), open("90", 6))
	r.expect("jumped to the end", "reading", 0.9, "Reading", 90.0, nil, nil)
	r.expectLog("jumped to the end", "10 6 min", "10 ~0-5 pages")
}

// The minutes are a setting.
func TestReadingMinutesSetting(t *testing.T) {
	r := newLooker(t)
	if err := r.svc.SetSettings(r.ctx, Settings{Highlights: true, ReadingMinutes: 10, RereadMinutes: 30}); err != nil {
		t.Fatal(err)
	}
	r.sendAt(lookDay(10, 15, 0), open("2", 9))
	if st, _ := r.libraryReading(r.b.ID); st != "want" {
		t.Errorf("nine of ten minutes: library %q, want want", st)
	}
	r.sendAt(lookDay(10, 15, 10), open("3", 10))
	if st, _ := r.libraryReading(r.b.ID); st != "reading" {
		t.Errorf("ten minutes: library %q, want reading", st)
	}
}

// Marked as being read by hand, a book needs no minutes, and what was looked
// at that day was reading.
func TestMarkedReadingByHandCountsTheDay(t *testing.T) {
	r := newLooker(t)
	now := time.Now().Truncate(time.Second)
	day := store.LookDayOf(now)[8:]
	r.sendAt(now.Add(-72*time.Hour), open("1", 3))
	r.sendAt(now, open("2", 7))
	r.expectLog("looks")
	r.setReading(r.b.ID, store.ReadingUpdate{Status: ptrTo("reading")})
	r.expectLog("by hand", day+" 4 min", day+" 3-6 pages")
}

// Finished on the Kobo without ever having been read for long: it is read,
// and the day counts.
func TestFinishedFromALook(t *testing.T) {
	r := newLooker(t)
	r.sendAt(lookDay(10, 15, 0), open("97", 3))
	r.sendAt(lookDay(11, 15, 0), open("98", 6))
	r.sendAt(lookDay(11, 15, 10), report{status: "Finished", started: 1, percent: "100", spent: 7})
	r.expect("finished", "read", 1.0, "Finished", 100.0, nil, nil)
	r.expectLog("finished", "11 4 min", "11 ~291-294 pages")
}

// oldBook is a book read, or given up, in the library long ago; the Kobo has it.
func oldBook(t *testing.T, status string) *rereader {
	t.Helper()
	r := newLooker(t)
	r.sendAt(lookDay(2, 15, 0), open("40", 100))
	r.exec(`UPDATE reading_states SET status = ?, progress = 1, rating = 4.5, started_at = ?, finished_at = ? WHERE book_id = ?`,
		status, lookDay(2, 10, 0).UTC(), lookDay(5, 10, 0).UTC(), r.b.ID)
	r.exec("UPDATE reading_changes SET changed_at = ? WHERE book_id = ?", lookDay(5, 10, 0).UTC(), r.b.ID)
	r.exec("DELETE FROM reading_log")
	return r
}

func (r *rereader) stateRow() string {
	r.t.Helper()
	return r.lines("SELECT json_array(status, progress, rating, started_at, finished_at) FROM reading_states WHERE book_id = ?", r.b.ID)[0]
}

// A read or given-up book keeps its status, dates and rating while somebody
// looks something up in it. Half an hour in one day brings one question; no
// means that nothing happened.
func TestLooksIntoAnOldBook(t *testing.T) {
	for _, status := range []string{"read", "dnf"} {
		t.Run(status, func(t *testing.T) {
			r := oldBook(t, status)
			row, before := r.stateRow(), r.counts()
			r.sendAt(lookDay(10, 15, 0), open("20", 120))
			r.sendAt(lookDay(11, 15, 0), open("30", 149))
			if r.asked() != 0 {
				t.Error("asked after 20 and 29 minutes on two days")
			}
			r.sendAt(lookDay(11, 16, 0), open("31", 150))
			first := r.asked()
			if first == 0 {
				t.Fatal("not asked after 30 minutes in a day")
			}
			if l, err := r.svc.RereadLook(r.ctx, r.b.ID); err != nil || l == nil || l.Day != "2026-12-11" || l.Minutes != 30 {
				t.Errorf("asked about %+v (%v), want 30 minutes on 11 December", l, err)
			}
			r.sendAt(lookDay(12, 15, 0), open("40", 190))
			if r.asked() != first {
				t.Error("asked twice")
			}
			if got := r.stateRow(); got != row {
				t.Errorf("reading state %s, want %s", got, row)
			}

			r.answer(ActionJustLook)
			if got := r.stateRow(); got != row {
				t.Errorf("after no: reading state %s, want %s", got, row)
			}
			r.expectLog("after no")
			if got := r.counts(); got != before {
				t.Errorf("events, pushes, review items: %v, want %v", got, before)
			}
			r.sendAt(lookDay(12, 16, 0), open("41", 200))
			if r.asked() != 0 {
				t.Error("asked again ten minutes after the no")
			}
			r.sendAt(lookDay(13, 16, 0), open("42", 235))
			if r.asked() == 0 {
				t.Error("not asked on a later day")
			}
		})
	}
}

// Yes: the book is being read again since the day it was read for long, and
// what was read since then counts. The look before it does not.
func TestRereadCountsFromItsDay(t *testing.T) {
	for _, status := range []string{"read", "dnf"} {
		t.Run(status, func(t *testing.T) {
			r := oldBook(t, status)
			r.sendAt(lookDay(10, 15, 0), open("41", 110))
			r.sendAt(lookDay(11, 15, 0), report{status: "Reading", started: 2, percent: "5", spent: 130})
			r.sendAt(lookDay(11, 16, 0), report{status: "Reading", started: 2, percent: "10", spent: 150})
			r.sendAt(lookDay(12, 16, 0), report{status: "Reading", started: 2, percent: "12", spent: 157})
			r.answer(ActionReread)
			r.expect("a reread", "reading", 0.12, "Reading", 12.0, nil, nil)
			r.expectStarted(lookDay(11, 14, 40))
			if at := r.finishedAt(r.b.ID); at.Valid {
				t.Errorf("still finished at %v", at.Time)
			}
			r.expectLog("a reread", "11 40 min", "11 0-30 pages", "12 7 min", "12 30-36 pages")
		})
	}
}

// Read to the end before the question was answered: yes makes it read since
// then, and asks for stars.
func TestRereadFinishedBeforeTheAnswer(t *testing.T) {
	r := oldBook(t, "read")
	r.sendAt(lookDay(11, 15, 0), report{status: "Reading", started: 2, percent: "50", spent: 200})
	r.sendAt(lookDay(12, 15, 0), report{status: "Finished", started: 2, percent: "100", spent: 300})
	if at := r.finishedAt(r.b.ID); !at.Time.Equal(lookDay(5, 10, 0)) {
		t.Errorf("finished %v before the answer, want the old date", at.Time)
	}
	r.answer(ActionReread)
	if st, p := r.libraryReading(r.b.ID); st != "read" || p.Float64 != 1 {
		t.Errorf("library %q at %v, want read at 1", st, p)
	}
	r.expectStarted(lookDay(11, 13, 20))
	if at := r.finishedAt(r.b.ID); !at.Time.Equal(lookDay(12, 15, 0)) {
		t.Errorf("finished %v, want %v", at.Time, lookDay(12, 15, 0))
	}
	r.expectLog("read again", "11 100 min", "11 0-150 pages", "12 100 min", "12 150-300 pages")
	if n := r.id("SELECT COUNT(*) FROM review_items WHERE kind = ? AND book_id = ?", review.KindRate, r.b.ID); n != 1 {
		t.Errorf("%d rating prompts, want 1", n)
	}
}

// Somebody else settled it before the answer came: the question goes, and an
// answer that is under way changes nothing.
func TestRereadQuestionSettledElsewhere(t *testing.T) {
	r := oldBook(t, "read")
	r.sendAt(lookDay(11, 15, 0), open("50", 140))
	item, err := r.st.RQ.GetReviewItem(r.ctx, r.asked())
	if err != nil {
		t.Fatal(err)
	}
	r.setReading(r.b.ID, store.ReadingUpdate{Status: ptrTo("want")})
	row := r.stateRow()
	if _, err := r.svc.RereadKind().Resolve(r.ctx, item, review.Decision{Action: ActionReread}); !errors.Is(err, review.ErrStale) {
		t.Errorf("late yes: %v, want ErrStale", err)
	}
	if got := r.stateRow(); got != row {
		t.Errorf("late yes: reading state %s, want %s", got, row)
	}
	r.svc.Review.CloseRated(r.ctx, r.b.ID)
	if r.asked() != 0 {
		t.Error("the question is still there")
	}
}

// A read book open on the Kobo is not closed there by a sync, until it is
// marked read in the library again.
func TestLookIsNotClosedOnTheKobo(t *testing.T) {
	r, k := readElsewhere(t)
	expect(t, "the Kobo has the Finished", k.sync())
	r.reportSoon(report{status: "Reading", started: 1, percent: "20", place: "kobo.20.1", spent: 105})
	r.exec("UPDATE books SET title = 'Renamed', updated_at = ? WHERE id = ?", time.Now().UTC(), r.b.ID)
	expect(t, "a changed book", k.sync(), "changed Renamed")
	r.expect("a look", "read", 1.0, "Reading", 20.0, "kobo.20.1", nil)
	r.setReading(r.b.ID, store.ReadingUpdate{Status: ptrTo("reading")})
	r.setReading(r.b.ID, store.ReadingUpdate{Status: ptrTo("read")})
	expect(t, "read again here", k.sync(), "finished "+r.b.UUID)
}
