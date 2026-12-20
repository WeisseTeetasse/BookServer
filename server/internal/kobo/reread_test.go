package kobo

// A book read again on the Kobo, and reports that only bring reading time
// (pass-4 review, findings 3 and 8).

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"bookserver/internal/review"
	"bookserver/internal/store"
)

// report is what a Kobo says about a book; empty parts are left out.
type report struct {
	status  string
	started int // TimesStartedReading
	percent string
	place   string // Location
	spent   int
	left    int
}

func (r report) body(uuid string, at time.Time) string {
	ts := at.UTC().Format(time.RFC3339)
	parts := []string{fmt.Sprintf(`"EntitlementId":%q,"LastModified":%q`, uuid, ts)}
	if r.status != "" {
		started := ""
		if r.started > 0 {
			started = fmt.Sprintf(`,"TimesStartedReading":%d`, r.started)
		}
		parts = append(parts, fmt.Sprintf(`"StatusInfo":{"Status":%q,"LastModified":%q%s}`, r.status, ts, started))
	}
	if r.percent != "" {
		place := ""
		if r.place != "" {
			place = fmt.Sprintf(`,"ContentSourceProgressPercent":%s,"Location":{"Value":%q,"Type":"KoboSpan","Source":"c.xhtml"}`, r.percent, r.place)
		}
		parts = append(parts, fmt.Sprintf(`"CurrentBookmark":{"ProgressPercent":%s,"LastModified":%q%s}`, r.percent, ts, place))
	}
	if r.spent > 0 {
		left := ""
		if r.left > 0 {
			left = fmt.Sprintf(`,"RemainingTimeMinutes":%d`, r.left)
		}
		parts = append(parts, fmt.Sprintf(`"Statistics":{"SpentReadingMinutes":%d,"LastModified":%q%s}`, r.spent, ts, left))
	}
	return `{"ReadingStates":[{` + strings.Join(parts, ",") + `}]}`
}

// rereader sends one Kobo's reports for one book, an hour apart, and checks
// what the Kobo is answered and what the library has after each.
type rereader struct {
	*env
	dev Device
	b   seeded
	at  time.Time
}

func newRereader(t *testing.T) *rereader {
	t.Helper()
	e := newEnv(t)
	e.settings(false, true)
	e.svc.Review = &review.Queue{Store: e.st}
	r := &rereader{env: e, b: e.addBook(bookSpec{Title: "Reread"}), dev: e.device("Libra"),
		at: time.Now().Add(-48 * time.Hour).Truncate(time.Second)}
	e.sync(r.dev, "")
	return r
}

func (r *rereader) send(rep report) {
	r.t.Helper()
	r.at = r.at.Add(time.Hour)
	putState(r.t, r.env, r.dev, r.b.UUID, rep.body(r.b.UUID, r.at))
}

// finished is the book read to the end, with the Kobo's last page stored.
func (r *rereader) finished() {
	r.t.Helper()
	r.send(report{status: "Reading", started: 1, percent: "40", place: "kobo.40.1", spent: 100, left: 150})
	r.send(report{status: "Finished", started: 1, percent: "100", place: "kobo.99.9", spent: 250, left: 1})
	r.expect("finished", "read", 1.0, "Finished", 100.0, "kobo.99.9", 1.0)
}

// expect checks the library row and the Kobo's GET state; nil is "not there".
// The place in the chapter comes with the place, or not at all.
func (r *rereader) expect(label, status string, progress any, koboStatus string, percent, place, left any) {
	r.t.Helper()
	st, p := r.libraryReading(r.b.ID)
	var got any
	if p.Valid {
		got = p.Float64
	}
	if st != status || got != progress {
		r.t.Errorf("%s: library %q at %v, want %q at %v", label, st, got, status, progress)
	}
	res, data := r.do("GET", r.base(r.dev)+"/v1/library/"+r.b.UUID+"/state", "")
	var states []any
	if err := json.Unmarshal(data, &states); err != nil || res.StatusCode != 200 || len(states) != 1 {
		r.t.Fatalf("%s: GET state %d %v %s", label, res.StatusCode, err, data)
	}
	s := states[0]
	if get(s, "StatusInfo", "Status") != koboStatus || get(s, "CurrentBookmark", "ProgressPercent") != percent ||
		(percent == nil || place != nil) && get(s, "CurrentBookmark", "ContentSourceProgressPercent") != percent ||
		get(s, "CurrentBookmark", "Location", "Value") != place || get(s, "Statistics", "RemainingTimeMinutes") != left {
		r.t.Errorf("%s: the Kobo gets %v, want %s at %v %%, place %v, %v minutes left", label, s, koboStatus, percent, place, left)
	}
}

// A finished book opened again starts without the last page: not on the Kobo,
// not in the library, also when the reports after it bring only reading time.
func TestRereadWithoutBookmark(t *testing.T) {
	r := newRereader(t)
	r.finished()
	r.send(report{status: "Reading", started: 2})
	r.expect("opened again", "reading", nil, "Reading", nil, nil, nil)
	r.send(report{spent: 255})
	r.expect("only reading time", "reading", nil, "Reading", nil, nil, nil)
	r.send(report{status: "Reading", started: 2, spent: 260})
	r.expect("status and reading time", "reading", nil, "Reading", nil, nil, nil)
	r.send(report{status: "Reading", started: 2, percent: "6", place: "kobo.6.1", spent: 270, left: 230})
	r.expect("first bookmark", "reading", 0.06, "Reading", 6.0, "kobo.6.1", 230.0)
	if n := r.id("SELECT spent_minutes FROM kobo_reading WHERE book_id = ?", r.b.ID); n != 270 {
		t.Errorf("time spent %d, want 270: it is a running total", n)
	}
}

// The bookmark that comes with the new reading counts, the last time left does not.
func TestRereadWithBookmark(t *testing.T) {
	r := newRereader(t)
	r.finished()
	r.send(report{status: "Reading", started: 2, percent: "2", place: "kobo.2.1"})
	r.expect("opened again", "reading", 0.02, "Reading", 2.0, "kobo.2.1", nil)
}

// A book marked unread on the Kobo and opened again starts anew too.
func TestRereadAfterUnread(t *testing.T) {
	r := newRereader(t)
	r.send(report{status: "Reading", started: 1, percent: "40", place: "kobo.40.1", spent: 100, left: 150})
	r.send(report{status: "ReadyToRead", started: 1})
	if st, p := r.libraryReading(r.b.ID); st != "want" || p.Valid {
		t.Fatalf("marked unread: library %q at %v", st, p)
	}
	r.send(report{status: "Reading", started: 2})
	r.expect("opened again", "reading", nil, "Reading", nil, nil, nil)
}

// A Kobo that finished and reopened a book between two reports only shows it
// by the number of times it started the book. The same number, or one where
// none was known, is the same reading.
func TestRereadSeenByTimesStarted(t *testing.T) {
	r := newRereader(t)
	r.send(report{status: "Reading", percent: "100", place: "kobo.99.9", spent: 100, left: 1})
	r.send(report{status: "Reading", started: 1, spent: 101})
	r.expect("number known now", "reading", 1.0, "Reading", 100.0, "kobo.99.9", 1.0)
	r.send(report{status: "Reading", started: 1, spent: 102})
	r.expect("same number", "reading", 1.0, "Reading", 100.0, "kobo.99.9", 1.0)
	r.send(report{status: "Reading", started: 2, percent: "3"})
	r.expect("started again, only a percentage", "reading", 0.03, "Reading", 3.0, nil, nil)
	r.send(report{status: "Reading", started: 2, percent: "50", place: "kobo.50.1", left: 0, spent: 110})
	r.send(report{status: "Reading", started: 3})
	if kr, err := koboReadingOf(r.ctx, r.st.R, r.b.ID); err != nil || kr.ProgressPercent != nil || kr.ContentPercent != nil || kr.Location != nil || kr.RemainMinutes != nil {
		t.Errorf("started a third time: stored %+v %v, want no position", kr, err)
	}
}

// Within one reading, a report without a bookmark says nothing about the position.
func TestSameReadingKeepsPosition(t *testing.T) {
	r := newRereader(t)
	r.send(report{status: "Reading", started: 1, percent: "40", place: "kobo.40.1", spent: 100, left: 150})
	r.send(report{spent: 110})
	r.expect("only reading time", "reading", 0.4, "Reading", 40.0, "kobo.40.1", 150.0)
	r.send(report{status: "Reading", started: 1, spent: 120, left: 140})
	r.expect("status and reading time", "reading", 0.4, "Reading", 40.0, "kobo.40.1", 140.0)
}

// A reread started in the library or on Hardcover: a Kobo that asks, and a
// new one at its first sync, are not sent to the last page.
func TestRereadStartedInLibrary(t *testing.T) {
	r := newRereader(t)
	r.finished()
	r.setReading(r.b.ID, store.ReadingUpdate{Status: ptrTo("reading")})
	r.expect("reading again in the library", "reading", nil, "Reading", nil, nil, nil)
	entries, _, _ := r.sync(r.device("Clara"), "")
	bm := get(entry(entries, "NewEntitlement", r.b.UUID), "ReadingState", "CurrentBookmark")
	if get(bm, "ProgressPercent") != nil || get(bm, "Location") != nil {
		t.Errorf("a new Kobo starts at %v, want no position", bm)
	}
}

// Progress taken over from Hardcover guards a book a Kobo opens for the first
// time as before: opening it is a new reading, but not one that ends the guard.
func TestNewReadingKeepsSeedGuard(t *testing.T) {
	r := newRereader(t)
	r.send(report{status: "ReadyToRead", percent: "0"})
	r.setReading(r.b.ID, store.ReadingUpdate{Status: ptrTo("reading"), Progress: ptrTo(0.6)})
	r.exec("UPDATE reading_states SET progress_seed = 0.6, progress_seeded_at = ? WHERE book_id = ?", time.Now().UTC(), r.b.ID)
	r.send(report{status: "Reading", started: 1})
	r.expect("opened, no bookmark", "reading", 0.6, "Reading", 60.0, nil, nil)
	r.send(report{status: "Reading", started: 1, percent: "2", place: "kobo.2.1", spent: 5, left: 300})
	r.expect("behind Hardcover", "reading", 0.6, "Reading", 60.0, nil, nil)
	r.send(report{status: "Reading", started: 1, percent: "62", place: "kobo.62.1", spent: 9, left: 90})
	r.expect("past it", "reading", 0.62, "Reading", 62.0, "kobo.62.1", 90.0)
}

// Reading time alone refreshes the pages (one library event) and is nothing
// for Hardcover or the review queue. The same report again changes nothing.
func TestTimeOnlyReportRefreshesPages(t *testing.T) {
	r := newRereader(t)
	prompts := func() int64 { return r.id("SELECT COUNT(*) FROM review_items") }
	step := func(label string, rep report, events, pushes int) {
		t.Helper()
		e0, p0, q0 := len(r.libraryCalls()), len(r.readingCalls()), prompts()
		r.send(rep)
		lib := r.libraryCalls()[e0:]
		if len(lib) != events || events > 0 && lib[0] != fmt.Sprint("updated ", []int64{r.b.ID}) {
			t.Errorf("%s: library events %v, want %d", label, lib, events)
		}
		if n := len(r.readingCalls()) - p0; n != pushes {
			t.Errorf("%s: %d pushes to Hardcover, want %d", label, n, pushes)
		}
		if n := prompts(); n != q0 {
			t.Errorf("%s: %d review items, want %d", label, n, q0)
		}
	}
	first := report{status: "Reading", started: 1, percent: "40", place: "kobo.40.1", spent: 100, left: 150}
	step("opened", first, 1, 1)
	step("the same again", first, 0, 0)
	more := first
	more.spent = 112
	step("more time spent", more, 1, 0)
	if n := r.loggedMinutes(r.b.ID); n != 12 {
		t.Errorf("%d minutes logged, want 12", n)
	}
	step("the same again", more, 0, 0)
	more.left = 140
	step("less time left", more, 1, 0)
	step("time only, no status", report{spent: 115}, 1, 0)
	step("the same again", report{spent: 115}, 0, 0)
}

// The second Kobo's reading time shows as well, though the book's total is
// the number the first one reported.
func TestTimeOnlyReportFromSecondKobo(t *testing.T) {
	r := newRereader(t)
	libra, clara := r.dev, r.device("Clara")
	r.send(report{status: "Reading", percent: "40", spent: 100})
	r.dev = clara
	r.send(report{status: "Reading", percent: "40", spent: 90})
	r.dev = libra
	r.send(report{status: "Reading", percent: "40", spent: 95}) // reset on the Libra: a new start
	r.dev = clara
	before := len(r.libraryCalls())
	r.send(report{status: "Reading", percent: "40", spent: 95}) // 5 more; the total stays 95
	if n := r.loggedMinutes(r.b.ID); n != 5 {
		t.Fatalf("%d minutes logged, want 5", n)
	}
	if n := len(r.libraryCalls()) - before; n != 1 {
		t.Errorf("%d library events, want 1", n)
	}
}

// ---- read elsewhere, then opened again on the Kobo ----

// readElsewhere is a book the Kobo had at its last page when it was marked
// read in the library or on Hardcover; the Finished went out to the Kobo once,
// and the Kobo has not synced since.
func readElsewhere(t *testing.T) (*rereader, *fakeKobo) {
	t.Helper()
	r := newRereader(t)
	k := r.kobo("Clara")
	r.dev = k.dev
	k.sync()
	r.send(report{status: "Reading", started: 1, percent: "100", place: "kobo.99.9", spent: 100, left: 1})
	k.sync()
	r.setReading(r.b.ID, store.ReadingUpdate{Status: ptrTo("read")})
	r.at = time.Now().Truncate(time.Second) // reports come after the Finished
	expect(t, "read elsewhere", k.sync(), "finished "+r.b.UUID)
	return r, k
}

// reportSoon is send, with a time just after now: the Finished went out now
// too, and a Kobo's clock may be minutes ahead.
func (r *rereader) reportSoon(rep report) {
	r.t.Helper()
	r.at = r.at.Add(10 * time.Second)
	putState(r.t, r.env, r.dev, r.b.UUID, rep.body(r.b.UUID, r.at))
}

// counts are the calls for the pages, Hardcover and the review queue.
func (r *rereader) counts() [3]int {
	return [3]int{len(r.libraryCalls()), len(r.readingCalls()), int(r.id("SELECT COUNT(*) FROM review_items"))}
}

// A book read elsewhere, whose Finished the Kobo is known to have, is being
// read again once the Kobo opens it, as after finishing it there.
func TestRereadOfBookReadElsewhere(t *testing.T) {
	r, k := readElsewhere(t)
	expect(t, "the Kobo has the Finished", k.sync())
	r.expect("read elsewhere", "read", 1.0, "Finished", 100.0, nil, nil)
	before := r.counts()
	r.reportSoon(report{status: "Reading", started: 1})
	r.expect("opened again", "reading", nil, "Reading", nil, nil, nil)
	if at := r.startedAt(r.b.ID); !at.Valid || at.Time.After(r.at) {
		t.Errorf("started at %v, want no later than %v", at, r.at)
	}
	if at := r.finishedAt(r.b.ID); at.Valid {
		t.Errorf("still finished at %v", at.Time)
	}
	if got, want := r.counts(), [3]int{before[0] + 1, before[1] + 1, before[2]}; got != want {
		t.Errorf("events, pushes, review items: %v, want %v", got, want)
	}
	r.reportSoon(report{spent: 105})
	r.expect("only reading time", "reading", nil, "Reading", nil, nil, nil)
	r.reportSoon(report{status: "Reading", started: 1, percent: "6", place: "kobo.6.1", spent: 110, left: 90})
	r.expect("first bookmark", "reading", 0.06, "Reading", 6.0, "kobo.6.1", 90.0)
	expect(t, "the Finished does not come back", k.sync())
}

// The Kobo opens the book before its next sync confirms that the Finished
// arrived. Until then the report may come from a Kobo that never got it, so
// the library waits; the sync settles it, and no second Finished goes out.
func TestRereadBeforeTheFinishedIsConfirmed(t *testing.T) {
	for _, bookmark := range []bool{false, true} {
		t.Run(fmt.Sprint("bookmark=", bookmark), func(t *testing.T) {
			r, k := readElsewhere(t)
			before := r.counts()
			r.reportSoon(report{status: "Reading", started: 1})
			opened := r.at
			var progress, percent, place, left any
			if bookmark {
				r.reportSoon(report{status: "Reading", started: 1, percent: "6", place: "kobo.6.1", spent: 110, left: 90})
				progress, percent, place, left = 0.06, 6.0, "kobo.6.1", 90.0
			} else {
				r.reportSoon(report{status: "Reading", started: 1, spent: 110})
			}
			r.expect("not settled", "read", 1.0, "Finished", 100.0, nil, nil)
			if n := r.counts(); n[1] != before[1] {
				t.Errorf("%d pushes to Hardcover before it is settled", n[1]-before[1])
			}
			mid := r.counts()
			expect(t, "next sync", k.sync())
			r.expect("settled", "reading", progress, "Reading", percent, place, left)
			if got, want := r.counts(), [3]int{mid[0] + 1, mid[1] + 1, before[2]}; got != want {
				t.Errorf("events, pushes, review items: %v, want %v", got, want)
			}
			if at := r.startedAt(r.b.ID); !at.Valid || at.Time.After(opened) {
				t.Errorf("started at %v, want the time it was opened, %v", at, opened)
			}
			expect(t, "afterwards", k.sync())
			r.expect("afterwards", "reading", progress, "Reading", percent, place, left)
		})
	}
}

// A Kobo that counts how often it started the book says so itself.
func TestRereadOfBookReadElsewhereByTimesStarted(t *testing.T) {
	r, k := readElsewhere(t)
	r.reportSoon(report{status: "Reading", started: 2})
	r.expect("opened again", "reading", nil, "Reading", nil, nil, nil)
	expect(t, "next sync", k.sync())
	r.expect("next sync", "reading", nil, "Reading", nil, nil, nil)
}

// A Kobo whose Finished got lost reads on in the same reading: the book stays
// Read, and the Finished is sent again.
func TestReadingOnAfterALostFinished(t *testing.T) {
	r := newRereader(t)
	k := r.kobo("Clara")
	r.dev = k.dev
	k.sync()
	r.send(report{status: "Reading", started: 1, percent: "40", place: "kobo.40.1", spent: 100, left: 150})
	k.sync()
	r.setReading(r.b.ID, store.ReadingUpdate{Status: ptrTo("read")})
	r.at = time.Now().Truncate(time.Second)
	expect(t, "read elsewhere", k.lose(), "finished "+r.b.UUID)
	before := r.counts()
	r.reportSoon(report{status: "Reading", started: 1, percent: "45", place: "kobo.45.1", spent: 110, left: 140})
	expect(t, "sent again", k.sync(), "finished "+r.b.UUID)
	r.expect("sent again", "read", 1.0, "Finished", 100.0, nil, nil)
	expect(t, "afterwards", k.sync())
	r.expect("afterwards", "read", 1.0, "Finished", 100.0, nil, nil)
	if n := r.counts(); n[1] != before[1] || n[2] != before[2] {
		t.Errorf("events, pushes, review items: %v, want no push and no item after %v", n, before)
	}
}

// What was decided in the library between opening the book and the sync that
// settles it stands.
func TestRereadGivenUpBeforeItIsSettled(t *testing.T) {
	r, k := readElsewhere(t)
	r.reportSoon(report{status: "Reading", started: 1, percent: "6"})
	r.setReading(r.b.ID, store.ReadingUpdate{Status: ptrTo("dnf")})
	k.sync()
	if st, _ := r.libraryReading(r.b.ID); st != "dnf" {
		t.Errorf("library %q, want dnf", st)
	}
}

// A new Kobo gets a read book as Finished. Opening it there is a reread too,
// also while another Kobo last reported it as being read.
func TestRereadOnANewKobo(t *testing.T) {
	r, _ := readElsewhere(t)
	k := r.kobo("Sage")
	r.dev = k.dev
	k.sync()
	r.reportSoon(report{status: "Reading", started: 1, percent: "3", place: "kobo.3.1"})
	r.expect("opened on the new Kobo", "reading", 0.03, "Reading", 3.0, "kobo.3.1", nil)
}
