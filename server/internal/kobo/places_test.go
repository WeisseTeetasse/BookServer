package kobo

// Places: the web reader and the Kobos share one place per book (owner,
// 2026-12-22): the newest one, by the rules a Kobo's reports always had.

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"bookserver/internal/epub/epubtest"
	"bookserver/internal/readertype"
	"bookserver/internal/review"
	"bookserver/internal/store"
)

// sharer is a book of 300 pages on a Kobo and in the web reader. Its KEPUB is
// spanKepub: files a and b with ten sentences each, so sentence 4 of b ("b4")
// is 50 + 4*5 = 70 % into the book, and one sentence is 15 pages.
type sharer struct {
	*rereader
	told int // PlaceChanged calls
}

func newSharer(t *testing.T) *sharer {
	t.Helper()
	r := &sharer{rereader: newLooker(t)}
	r.putFile(r.b.ID, "kepub", "books/"+r.b.UUID+"/book.kepub.epub", spanKepub())
	r.svc.PlaceChanged = func(id int64) {
		if id != r.b.ID {
			t.Errorf("place of book %d changed, want %d", id, r.b.ID)
		}
		r.told++
	}
	return r
}

// reading is a book that is being read since 1 December.
func (r *sharer) reading() *sharer {
	r.t.Helper()
	r.status("reading", lookDay(1, 8, 0))
	return r
}

// status sets the library's status, as done on that day.
func (r *sharer) status(status string, at time.Time) {
	r.t.Helper()
	r.setReading(r.b.ID, store.ReadingUpdate{Status: &status, StartedAt: &at, FinishedAt: &at})
	r.exec("UPDATE reading_changes SET changed_at = ? WHERE book_id = ?", at.UTC(), r.b.ID)
}

func percentAt(place string) int {
	n := int(place[1]-'0') * 5
	if place[0] == 'b' {
		n += 50
	}
	return n
}

// kobo is a report of a Kobo at a place ("": without one).
func (r *sharer) kobo(dev Device, at time.Time, status, place string, spent int) {
	r.t.Helper()
	ts := at.UTC().Format(time.RFC3339)
	body := fmt.Sprintf(`"EntitlementId":%q,"LastModified":%q,"StatusInfo":{"Status":%q,"LastModified":%q,"TimesStartedReading":1},
		"Statistics":{"SpentReadingMinutes":%d,"LastModified":%q}`, r.b.UUID, ts, status, ts, spent, ts)
	if place != "" {
		percent := percentAt(place)
		if status == "Finished" {
			percent = 100
		}
		body += fmt.Sprintf(`,"CurrentBookmark":{"LastModified":%q,"ProgressPercent":%d,"ContentSourceProgressPercent":%d,
			"Location":{"Value":"kobo.%c.1","Type":"KoboSpan","Source":"OEBPS/%c.html"}}`, ts, percent, percent, place[1], place[0])
	}
	putState(r.t, r.env, dev, r.b.UUID, `{"ReadingStates":[{`+body+`}]}`)
}

// web is a report of a reader window at a place.
func (r *sharer) web(session string, at time.Time, place string, seconds int, more ...func(*WebReport)) {
	r.t.Helper()
	if err := r.tryWeb(session, at, place, seconds, more...); err != nil {
		r.t.Fatal(err)
	}
}

func (r *sharer) tryWeb(session string, at time.Time, place string, seconds int, more ...func(*WebReport)) error {
	w := WebReport{Session: session, At: at, File: "OEBPS/" + place[:1] + ".html", Span: "kobo." + place[1:] + ".1", Seconds: int64(seconds)}
	for _, f := range more {
		f(&w)
	}
	return r.svc.WebReading(r.ctx, r.meta(), w)
}

func finished(w *WebReport) { w.Finished = true }

func lookup(seconds int64) func(*WebReport) {
	return func(w *WebReport) { w.Lookup, w.LookupSeconds = true, seconds }
}

func (r *sharer) meta() *store.BookMeta {
	r.t.Helper()
	b, err := r.st.LoadBookMeta(r.ctx, []int64{r.b.ID})
	if err != nil || len(b) != 1 {
		r.t.Fatal(err)
	}
	return b[0]
}

func (r *sharer) places() WebPlaces {
	r.t.Helper()
	p, err := r.svc.Places(r.ctx, r.meta())
	if err != nil {
		r.t.Fatal(err)
	}
	return p
}

// name is a place as "b4 web": the sentence and who came there; "" is none.
func name(p *WebPlace) string {
	if p == nil {
		return ""
	}
	who := "kobo"
	if p.Web {
		who = "web"
	}
	return fmt.Sprintf("%c%s %s", p.File[len("OEBPS/")], p.Span[len("kobo."):len(p.Span)-len(".1")], who)
}

// at checks where the web reader reads on, and what it asks about.
func (r *sharer) readsOn(label, place, other string) {
	r.t.Helper()
	p := r.places()
	if name(p.Place) != place || name(p.Other) != other {
		r.t.Errorf("%s: the web reader opens at %q and asks about %q, want %q and %q", label, name(p.Place), name(p.Other), place, other)
	}
	if p.Place != nil && p.Place.Span != "" && (p.Place.Percent == nil || *p.Place.Percent != float64(percentAt(place))) {
		r.t.Errorf("%s: at %v %%, want %d", label, p.Place.Percent, percentAt(place))
	}
}

// asks is what a Kobo gets when it opens the book: status, sentence, and the
// time of it.
func (r *sharer) asks(dev Device) (status, place string, at time.Time) {
	r.t.Helper()
	_, data := r.do("GET", r.base(dev)+"/v1/library/"+r.b.UUID+"/state", "")
	var states []any
	if err := json.Unmarshal(data, &states); err != nil || len(states) != 1 {
		r.t.Fatalf("state: %v %s", err, data)
	}
	return stateOf(r.t, states[0])
}

func stateOf(t *testing.T, s any) (status, place string, at time.Time) {
	t.Helper()
	at, ok := parseTS(fmt.Sprint(get(s, "LastModified")))
	if !ok {
		t.Fatalf("state without a time: %v", s)
	}
	if src, ok := get(s, "CurrentBookmark", "Location", "Source").(string); ok {
		v := get(s, "CurrentBookmark", "Location", "Value").(string)
		place = src[len("OEBPS/"):len("OEBPS/")+1] + v[len("kobo."):len(v)-len(".1")]
	}
	return get(s, "StatusInfo", "Status").(string), place, at
}

// koboOpens checks what a Kobo is told that last reported at `last`: a place,
// and whether it asks to go there (its answer must be newer for that).
func (r *sharer) koboOpens(label string, dev Device, last time.Time, wantStatus, wantPlace string, wantNewer bool) {
	r.t.Helper()
	st, place, at := r.asks(dev)
	if st != wantStatus || place != wantPlace || at.After(last) != wantNewer {
		r.t.Errorf("%s: the Kobo gets %s at %q from %v (it reported at %v), want %s at %q, newer %v",
			label, st, place, at.Local(), last, wantStatus, wantPlace, wantNewer)
	}
}

func (r *sharer) library(label, status string, progress any) {
	r.t.Helper()
	st, p := r.libraryReading(r.b.ID)
	var got any
	if p.Valid {
		got = p.Float64
	}
	if st != status || got != progress {
		r.t.Errorf("%s: library %q at %v, want %q at %v", label, st, got, status, progress)
	}
}

func (r *sharer) minutes(label string, kobo, web, look int64) {
	r.t.Helper()
	var k, w, l int64
	if err := r.st.R.QueryRowContext(r.ctx, "SELECT COALESCE(spent_minutes, 0), web_minutes, look_minutes FROM kobo_reading WHERE book_id = ?", r.b.ID).Scan(&k, &w, &l); err != nil {
		r.t.Fatal(err)
	}
	if k != kobo || w != web || l != look {
		r.t.Errorf("%s: %d Kobo, %d web, %d look minutes; want %d, %d, %d", label, k, w, l, kobo, web, look)
	}
}

// The newest place wins, whoever has it (the plan's table of cases).
func TestNewestPlaceWins(t *testing.T) {
	at := func(hour, min int) time.Time { return lookDay(10, hour, min) }
	for _, tc := range []struct {
		name         string
		do           func(r *sharer)
		place, other string // in the web reader
		last         time.Time
		koboPlace    string // what the Kobo gets
		koboAsks     bool
		progress     float64
		log          []string
	}{
		{"web, then Kobo", func(r *sharer) {
			r.web("window-1", at(9, 0), "a2", 600)
			r.kobo(r.dev, at(10, 0), "Reading", "a4", 5)
		}, "a4 kobo", "", at(10, 0), "a4", false, 0.2, []string{"10 15 min", "10 30-60 pages"}},
		{"Kobo, then web", func(r *sharer) {
			r.kobo(r.dev, at(9, 0), "Reading", "a2", 5)
			r.web("window-1", at(10, 0), "a4", 600)
		}, "a4 web", "", at(9, 0), "a4", true, 0.2, []string{"10 15 min", "10 30-60 pages"}},
		{"web behind the Kobo, gone back to", func(r *sharer) {
			r.kobo(r.dev, at(9, 0), "Reading", "b4", 5)
			r.web("window-1", at(10, 0), "a4", 60)
		}, "a4 web", "", at(9, 0), "a4", true, 0.2, []string{"10 6 min"}},
		{"Kobo closed without a page turned", func(r *sharer) {
			r.kobo(r.dev, at(9, 0), "Reading", "a2", 5)
			r.web("window-1", at(10, 0), "a4", 600)
			r.kobo(r.dev, at(11, 0), "Reading", "a2", 7)
		}, "a4 web", "", at(11, 0), "a4", true, 0.2, []string{"10 17 min", "10 30-60 pages"}},
		{"Kobo: no, and a page turned", func(r *sharer) {
			r.kobo(r.dev, at(9, 0), "Reading", "a2", 5)
			r.web("window-1", at(10, 0), "a4", 600)
			r.kobo(r.dev, at(11, 0), "Reading", "a3", 7)
		}, "a3 kobo", "a4 web", at(11, 0), "a3", false, 0.15, []string{"10 17 min", "10 30-60 pages"}},
		{"Kobo offline and ahead", func(r *sharer) {
			r.kobo(r.dev, at(8, 0), "Reading", "a2", 5)
			r.web("window-1", at(10, 0), "a4", 600)
			r.kobo(r.dev, at(9, 0), "Reading", "b4", 45)
		}, "a4 web", "b4 kobo", at(9, 0), "a4", true, 0.2, []string{"10 55 min", "10 30-60 pages"}},
		{"Kobo offline and behind", func(r *sharer) {
			r.kobo(r.dev, at(8, 0), "Reading", "a2", 5)
			r.web("window-1", at(10, 0), "a4", 600)
			r.kobo(r.dev, at(9, 0), "Reading", "a3", 25)
		}, "a4 web", "", at(9, 0), "a4", true, 0.2, []string{"10 35 min", "10 30-60 pages"}},
		{"Kobo offline, but the web was only opened since", func(r *sharer) {
			r.kobo(r.dev, at(8, 0), "Reading", "a2", 5)
			r.web("window-1", at(10, 0), "a2", 60)
			r.kobo(r.dev, at(9, 0), "Reading", "a4", 25)
		}, "a4 kobo", "", at(10, 0), "a4", false, 0.2, []string{"10 26 min", "10 30-60 pages"}},
		{"a report sent twice", func(r *sharer) {
			for range 2 {
				r.web("window-1", at(9, 0), "a2", 600)
			}
			for range 2 {
				r.kobo(r.dev, at(10, 0), "Reading", "a4", 5)
			}
		}, "a4 kobo", "", at(10, 0), "a4", false, 0.2, []string{"10 15 min", "10 30-60 pages"}},
		{"web, sent later without signal", func(r *sharer) {
			r.kobo(r.dev, at(10, 0), "Reading", "a4", 5)
			r.web("window-1", at(9, 0), "b4", 600)
		}, "a4 kobo", "b4 web", at(10, 0), "a4", false, 0.2, []string{"10 15 min"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSharer(t).reading()
			tc.do(r)
			r.readsOn("after it", tc.place, tc.other)
			r.koboOpens("after it", r.dev, tc.last, "Reading", tc.koboPlace, tc.koboAsks)
			r.library("after it", "reading", tc.progress)
			r.expectLog("after it", tc.log...)
			if n := r.asked(); n != 0 {
				t.Errorf("%d review items, want none", n)
			}
		})
	}
}

// Every Kobo has its own last place: the one that was not moved does not take
// the book back from the other one either.
func TestPlacesOfTwoKobos(t *testing.T) {
	r := newSharer(t).reading()
	other := r.device("Clara")
	r.exec("UPDATE kobo_devices SET created_at = ?", lookDay(1, 0, 0).UTC())
	r.kobo(other, lookDay(10, 8, 0), "Reading", "a1", 3)
	r.kobo(r.dev, lookDay(10, 9, 0), "Reading", "a5", 30)
	r.kobo(other, lookDay(10, 10, 0), "Reading", "a1", 4)
	r.readsOn("the other one closed", "a5 kobo", "")
	r.koboOpens("the other one", other, lookDay(10, 10, 0), "Reading", "a5", true)
	r.expectLog("both", "10 34 min", "10 15-75 pages")

	// Deleted with the Kobo.
	r.exec("DELETE FROM kobo_devices WHERE id = ?", other.ID)
	if got := r.lines("SELECT source_key FROM reading_places"); !slices.Equal(got, []string{fmt.Sprint(r.dev.ID)}) {
		t.Errorf("places of %v left, want those of %d", got, r.dev.ID)
	}
}

// A place that is further ahead is asked about once: an answer settles it, and
// so does reading past it.
func TestChooseAPlace(t *testing.T) {
	setup := func(t *testing.T) (*sharer, time.Time) {
		r := newSharer(t).reading()
		r.kobo(r.dev, lookDay(10, 8, 0), "Reading", "a2", 5)
		r.web("window-1", lookDay(12, 10, 0), "a4", 600)
		r.kobo(r.dev, lookDay(11, 9, 0), "Reading", "b4", 45) // was offline
		r.readsOn("before", "a4 web", "b4 kobo")
		at := r.places().Other.At
		if !at.Equal(lookDay(11, 9, 0)) {
			t.Fatalf("the other place is from %v, want %v", at.Local(), lookDay(11, 9, 0))
		}
		r.told = 0
		return r, at
	}
	t.Run("keep the newest", func(t *testing.T) {
		r, at := setup(t)
		if err := r.svc.KeepPlace(r.ctx, r.meta(), false, at); err != nil {
			t.Fatal(err)
		}
		r.readsOn("kept", "a4 web", "")
		r.library("kept", "reading", 0.2)
		if r.told != 1 {
			t.Errorf("told windows %d times, want once", r.told)
		}
		if err := r.svc.KeepPlace(r.ctx, r.meta(), false, at); !errors.Is(err, readertype.ErrConflict) {
			t.Errorf("answered twice: %v, want a conflict", err)
		}
	})
	t.Run("go to the other", func(t *testing.T) {
		r, at := setup(t)
		pushes := len(r.readingCalls())
		if err := r.svc.KeepPlace(r.ctx, r.meta(), true, at); err != nil {
			t.Fatal(err)
		}
		r.readsOn("gone there", "b4 kobo", "")
		r.library("gone there", "reading", 0.7)
		// The pages were read on the day the Kobo was there.
		r.expectLog("gone there", "10 5 min", "11 40 min", "12 10 min", "12 30-60 pages", "11 60-210 pages")
		if n := len(r.readingCalls()) - pushes; n != 1 {
			t.Errorf("%d pushes to Hardcover, want 1", n)
		}
		r.koboOpens("gone there", r.dev, lookDay(11, 9, 0), "Reading", "b4", true)
	})
	t.Run("another time than shown", func(t *testing.T) {
		r, at := setup(t)
		if err := r.svc.KeepPlace(r.ctx, r.meta(), true, at.Add(-time.Minute)); !errors.Is(err, readertype.ErrConflict) {
			t.Errorf("%v, want a conflict", err)
		}
		r.readsOn("refused", "a4 web", "b4 kobo")
	})
	t.Run("read past it", func(t *testing.T) {
		r, _ := setup(t)
		r.web("window-1", lookDay(12, 11, 0), "b5", 1200)
		r.readsOn("past it", "b5 web", "")
		r.web("window-1", lookDay(12, 12, 0), "a5", 1260)
		r.readsOn("and back", "a5 web", "")
	})
}

// A window that was open before the Kobo read on does not know the Kobo's
// place; one opened at it does.
func TestWebLeavesTheKobosPlace(t *testing.T) {
	r := newSharer(t).reading()
	r.web("old-window", lookDay(10, 9, 0), "a1", 60)
	r.kobo(r.dev, lookDay(10, 10, 0), "Reading", "b2", 30)
	r.web("old-window", lookDay(10, 11, 0), "a2", 120)
	r.readsOn("an old window went on", "a2 web", "b2 kobo")
}

// A phone that read on without signal reports after another window did: its
// minutes count, and its place is asked about, not lost. When the other window
// was only opened meanwhile, the phone's place is the newest.
func TestTwoWindows(t *testing.T) {
	r := newSharer(t).reading()
	r.web("the-mac-1", lookDay(10, 8, 0), "a2", 60)
	r.web("the-mac-2", lookDay(10, 12, 0), "a3", 60)
	r.web("the-phone", lookDay(10, 10, 0), "b1", 1800)
	r.readsOn("the phone was ahead", "a3 web", "b1 web")
	r.minutes("the phone was ahead", 0, 32, 0)
	if err := r.svc.KeepPlace(r.ctx, r.meta(), true, r.places().Other.At); err != nil {
		t.Fatal(err)
	}
	r.readsOn("chosen", "b1 web", "")
	r.library("chosen", "reading", 0.55)
	r.web("the-mac-2", lookDay(10, 13, 0), "a3", 120) // still open, not moved
	r.readsOn("the other window did not move", "b1 web", "")

	r = newSharer(t).reading()
	r.web("the-mac-1", lookDay(10, 8, 0), "a2", 60)
	r.web("the-mac-2", lookDay(10, 12, 0), "a2", 60)
	r.web("the-phone", lookDay(10, 10, 0), "b1", 1800)
	r.readsOn("the Mac was only opened", "b1 web", "")
}

// Minutes of a Kobo whose reports arrive in the wrong order count once: its
// total only grows.
func TestOlderReportOfTheSameKobo(t *testing.T) {
	r := newSharer(t).reading()
	r.kobo(r.dev, lookDay(10, 10, 0), "Reading", "a2", 40)
	r.kobo(r.dev, lookDay(10, 9, 0), "Reading", "a1", 30)
	r.kobo(r.dev, lookDay(10, 11, 0), "Reading", "a3", 45)
	r.expectLog("in the wrong order", "10 45 min", "10 30-45 pages")
	r.minutes("in the wrong order", 45, 0, 0)
	r.readsOn("in the wrong order", "a3 kobo", "")
}

// Pages count on the day they were read, though something was heard of the
// book since.
func TestLatePlaceCountsOnItsDay(t *testing.T) {
	r := newSharer(t).reading()
	r.kobo(r.dev, lookDay(9, 9, 0), "Reading", "a1", 5)
	r.web("window-1", lookDay(10, 9, 0), "a2", 60)
	r.web("window-1", lookDay(12, 9, 0), "a2", 120)
	r.kobo(r.dev, lookDay(11, 9, 0), "Reading", "a4", 25)
	r.readsOn("late", "a4 kobo", "")
	r.expectLog("late", "09 5 min", "10 1 min", "11 20 min", "12 1 min", "10 15-30 pages", "11 30-60 pages")
}

// Two pages further is not worth a question.
func TestAFewPagesAheadAreNotAskedAbout(t *testing.T) {
	r := newSharer(t).reading()
	r.exec("UPDATE books SET page_count = 30") // a sentence is a page and a half
	r.kobo(r.dev, lookDay(10, 8, 0), "Reading", "a1", 5)
	r.web("window-1", lookDay(10, 12, 0), "a4", 60)
	r.kobo(r.dev, lookDay(10, 9, 0), "Reading", "a5", 10)
	r.readsOn("a page and a half", "a4 web", "")
	r.kobo(r.dev, lookDay(10, 10, 0), "Reading", "a6", 15)
	r.readsOn("three pages", "a4 web", "a6 kobo")
}

// A look in the web reader becomes the book's place when the book is set to
// Reading, and is counted once; one from before that reading does not.
func TestReadingStartedAfterAWebLook(t *testing.T) {
	r := newSharer(t)
	r.kobo(r.dev, lookDay(10, 9, 0), "Reading", "a1", 1)
	r.web("window-1", lookDay(10, 10, 0), "a4", 120)
	r.status("reading", lookDay(10, 8, 0))
	r.readsOn("set to Reading", "a4 web", "")
	r.koboOpens("set to Reading", r.dev, lookDay(10, 9, 0), "Reading", "a4", true)
	counted := r.readingLog()
	r.web("window-1", lookDay(10, 10, 1), "a4", 130)
	r.expectLog("read on there", counted...) // the leap to a4 was leafing, not reading
	r.library("read on there", "reading", 0.2)
	r.web("window-1", lookDay(10, 10, 5), "a5", 360)
	r.library("a page on", "reading", 0.25)

	r = newSharer(t)
	r.web("window-1", lookDay(5, 10, 0), "a4", 120)
	r.status("reading", lookDay(10, 8, 0))
	r.readsOn("a look from days before", "", "")
}

// A look into the book in the web reader follows the Kobo's rule: from the
// first day with five minutes in it, it is being read.
func TestWebLooksIntoABookToRead(t *testing.T) {
	r := newSharer(t)
	r.web("window-1", lookDay(10, 9, 0), "a2", 240)
	r.web("window-2", lookDay(11, 9, 0), "a3", 200)
	r.library("two short looks", "want", nil)
	r.expectLog("two short looks")
	r.minutes("two short looks", 0, 7, 7)
	r.readsOn("two short looks", "a3 web", "")
	r.koboOpens("two short looks", r.dev, lookDay(11, 9, 0), "ReadyToRead", "", true)
	if n := len(r.readingCalls()); n != 0 {
		t.Errorf("%d pushes to Hardcover for looks, want 0", n)
	}

	r.web("window-2", lookDay(11, 9, 10), "a4", 380)
	r.library("five minutes in a day", "reading", 0.2)
	r.expectStarted(lookDay(11, 8, 57)) // three minutes were in at 9:00
	r.minutes("five minutes in a day", 0, 10, 4)
	r.expectLog("five minutes in a day", "11 6 min", "11 ~30-35 pages")
	r.koboOpens("being read", r.dev, lookDay(11, 9, 0), "Reading", "a4", true)
}

// Minutes of a Kobo and of the web reader on one day add up to a look that is
// long enough.
func TestLooksAddUpAcrossSources(t *testing.T) {
	r := newSharer(t)
	r.kobo(r.dev, lookDay(10, 9, 0), "Reading", "a0", 3)
	r.library("three on the Kobo", "want", nil)
	r.web("window-1", lookDay(10, 10, 0), "a1", 120)
	r.library("and two in the web reader", "reading", 0.05)
	r.minutes("both", 3, 2, 0)
	r.expectStarted(lookDay(10, 8, 57))
}

// Something looked up counts its minutes but moves no place, until it was read
// for as long as makes a book one that is being read.
func TestLookupMovesNoPlace(t *testing.T) {
	r := newSharer(t).reading()
	r.web("window-1", lookDay(10, 9, 0), "a2", 600)
	r.web("window-1", lookDay(10, 9, 4), "b3", 840, lookup(240))
	r.readsOn("looked up", "a2 web", "")
	r.library("looked up", "reading", 0.1)
	r.minutes("looked up", 0, 14, 0)
	r.web("window-1", lookDay(10, 9, 5), "b3", 899, lookup(299))
	r.readsOn("a second short", "a2 web", "")
	r.web("window-1", lookDay(10, 9, 6), "b3", 900, lookup(300))
	r.readsOn("read there", "b3 web", "")
	r.library("read there", "reading", 0.65)

	r.web("window-2", lookDay(10, 10, 0), "a7", 10, lookup(5))
	r.readsOn("another window", "b3 web", "")
	r.web("window-2", lookDay(10, 10, 1), "a7", 20) // "read on from here"
	r.readsOn("taken over", "a7 web", "")
}

// Finished in the web reader is finished: read on that day, with the prompt
// for stars, and the Kobo learns it. The window saying so again does nothing.
func TestFinishedInTheWebReader(t *testing.T) {
	r := newSharer(t).reading()
	r.web("window-1", lookDay(10, 9, 0), "b8", 600)
	r.web("window-1", lookDay(10, 9, 5), "b9", 900, finished)
	r.library("finished", "read", 1.0)
	if at := r.finishedAt(); !at.Equal(lookDay(10, 9, 5)) {
		t.Errorf("finished %v, want %v", at.Local(), lookDay(10, 9, 5))
	}
	if n := r.count(review.KindRate); n != 1 {
		t.Errorf("%d rating prompts, want 1", n)
	}
	r.readsOn("finished", "", "")
	r.expectLog("finished", "10 15 min", "10 270-300 pages")
	k := &fakeKobo{e: r.env, dev: r.dev}
	k.wipe()
	k.sync()
	if !k.done[r.b.UUID] {
		t.Error("the Kobo does not have it as finished")
	}

	r.status("reading", lookDay(11, 8, 0)) // read again
	r.web("window-1", lookDay(11, 9, 0), "b9", 900, finished)
	if st, _ := r.libraryReading(r.b.ID); st != "reading" {
		t.Errorf("an old window's Finished ended the new reading: %q", st)
	}
}

func (r *sharer) finishedAt() time.Time {
	r.t.Helper()
	b := r.meta()
	if !b.Reading.FinishedAt.Valid {
		r.t.Fatal("no finish date")
	}
	return b.Reading.FinishedAt.Time
}

func (r *sharer) count(kind string) int64 {
	r.t.Helper()
	return r.id("SELECT COUNT(*) FROM review_items WHERE kind = ? AND book_id = ?", kind, r.b.ID)
}

// A look into a read book in the web reader changes nothing, and no Kobo hears
// of it. From half an hour on the shared question comes up; a yes goes on from
// the look's place, though the Kobo still calls the book finished.
func TestWebLookIntoAReadBook(t *testing.T) {
	r := newSharer(t).reading()
	r.kobo(r.dev, lookDay(5, 9, 0), "Reading", "b8", 60)
	r.kobo(r.dev, lookDay(5, 10, 0), "Finished", "b9", 70)
	r.exec("DELETE FROM review_items")
	r.exec("UPDATE reading_changes SET changed_at = ? WHERE field = 'status'", lookDay(5, 10, 0).UTC())
	counted := r.readingLog()
	before := r.counts()
	was, place, at := r.asks(r.dev)

	r.web("window-1", lookDay(10, 9, 0), "a3", 600)
	r.library("a look", "read", 1.0)
	r.expectLog("a look", counted...)
	if got := r.counts(); got != before {
		t.Errorf("events, pushes, review items after a look: %v, want %v", got, before)
	}
	if s, p, w := r.asks(r.dev); s != was || p != place || !w.Equal(at) {
		t.Errorf("the Kobo gets %s %s %v after a look, want %s %s %v", s, p, w, was, place, at)
	}
	r.readsOn("the look's place", "a3 web", "")

	r.web("window-1", lookDay(10, 9, 30), "a5", 1800)
	if n := r.count(review.KindReread); n != 1 {
		t.Fatalf("%d questions whether it is reread, want 1", n)
	}
	r.answer(ActionReread)
	r.library("reread", "reading", 0.25)
	r.minutes("reread", 70, 30, 0)
	r.readsOn("reread", "a5 web", "")
	r.koboOpens("reread", r.dev, lookDay(5, 10, 0), "Reading", "a5", true)

	// The Kobo still has the last reading's end, and says so when it is opened
	// and closed.
	r.kobo(r.dev, lookDay(10, 12, 0), "Finished", "b9", 70)
	r.library("the Kobo repeats its Finished", "reading", 0.25)
	r.readsOn("the Kobo repeats its Finished", "a5 web", "")
	r.koboOpens("the Kobo repeats its Finished", r.dev, lookDay(10, 12, 0), "Reading", "a5", true)
	if n := r.count(review.KindRate); n != 0 {
		t.Errorf("%d rating prompts, want none", n)
	}
	if got := r.lines("SELECT status || ' ' || source_key FROM kobo_reading"); !slices.Equal(got, []string{"Reading -1"}) {
		t.Errorf("the book's state is %q, want the web's Reading", got)
	}
	// Opened there, it joins the reread instead of starting one of its own.
	r.kobo(r.dev, lookDay(10, 13, 0), "Reading", "", 71)
	r.readsOn("opened on the Kobo", "a5 web", "")
	r.library("opened on the Kobo", "reading", 0.25)
}

// The question about a reread goes on from the newest place, not from the
// source heard of last.
func TestRereadGoesOnFromTheNewestPlace(t *testing.T) {
	r := newSharer(t)
	r.status("read", lookDay(2, 9, 0))
	r.kobo(r.dev, lookDay(10, 9, 0), "Reading", "a2", 25)
	r.web("window-1", lookDay(10, 10, 0), "b1", 600)
	r.kobo(r.dev, lookDay(10, 11, 0), "Reading", "a2", 26)
	r.readsOn("looks", "b1 web", "")
	r.answer(ActionReread)
	r.readsOn("reread", "b1 web", "")
	r.library("reread", "reading", 0.55)
}

// A reread that was finished in the web reader before the question was
// answered is one more reading of the book, finished then.
func TestRereadFinishedInTheWebReader(t *testing.T) {
	r := newSharer(t)
	r.status("read", lookDay(2, 9, 0))
	r.web("window-1", lookDay(10, 9, 0), "a5", 1800)
	r.web("window-1", lookDay(10, 11, 0), "b9", 9000, finished)
	r.answer(ActionReread)
	r.library("yes", "read", 1.0)
	if at := r.finishedAt(); !at.Equal(lookDay(10, 11, 0)) {
		t.Errorf("finished %v, want %v", at.Local(), lookDay(10, 11, 0))
	}
	if n := r.count(review.KindRate); n != 1 {
		t.Errorf("%d rating prompts, want 1", n)
	}
}

// A book the Kobo finished while it was offline is read, on that day, though
// the web reader was in it since. A status given by hand since stays.
func TestLateFinish(t *testing.T) {
	r := newSharer(t).reading()
	r.kobo(r.dev, lookDay(8, 9, 0), "Reading", "b2", 60)
	r.web("window-1", lookDay(12, 9, 0), "b3", 120)
	r.kobo(r.dev, lookDay(10, 9, 0), "Finished", "b9", 160)
	r.library("finished two days before", "read", 1.0)
	if at := r.finishedAt(); !at.Equal(lookDay(10, 9, 0)) {
		t.Errorf("finished %v, want %v", at.Local(), lookDay(10, 9, 0))
	}
	if n := r.count(review.KindRate); n != 1 {
		t.Errorf("%d rating prompts, want 1", n)
	}
	r.readsOn("finished", "", "")
	r.minutes("finished", 160, 2, 0)

	// Finished on the Kobo before the web reader made it a book being read.
	r = newSharer(t)
	r.web("window-1", lookDay(12, 9, 0), "a2", 600)
	r.library("ten minutes in the web reader", "reading", 0.1)
	r.kobo(r.dev, lookDay(10, 9, 0), "Finished", "b9", 160)
	r.library("finished before that", "read", 1.0)

	r = newSharer(t).reading()
	r.kobo(r.dev, lookDay(8, 9, 0), "Reading", "b2", 60)
	r.web("window-1", lookDay(12, 9, 0), "b3", 120)
	r.status("dnf", lookDay(12, 10, 0))
	r.kobo(r.dev, lookDay(10, 9, 0), "Finished", "b9", 160)
	if st, _ := r.libraryReading(r.b.ID); st != "dnf" {
		t.Errorf("given up since: %q, want dnf", st)
	}
}

// Minutes that came in after the book was finished, from before it was, are
// reading and not looks.
func TestLateMinutesOfAReadBook(t *testing.T) {
	r := newSharer(t).reading()
	r.kobo(r.dev, lookDay(8, 9, 0), "Reading", "b2", 60)
	r.web("window-1", lookDay(12, 9, 0), "b9", 600, finished)
	r.kobo(r.dev, lookDay(10, 9, 0), "Reading", "b5", 100)
	r.library("read", "read", 1.0)
	r.minutes("read", 100, 10, 0)
	if got := r.readingLog(); !slices.Contains(got, "10 40 min") {
		t.Errorf("counted %q, want 40 minutes on the 10th", got)
	}
}

// A Kobo that never opened the book does not make it unread again when it says
// so; one on which it is marked unread does.
func TestUnreadFromAKobo(t *testing.T) {
	r := newSharer(t)
	k := &fakeKobo{e: r.env, dev: r.dev}
	k.wipe()
	k.sync()
	r.kobo(r.dev, lookDay(9, 9, 0), "ReadyToRead", "", 0)
	r.web("window-1", lookDay(10, 9, 0), "a4", 600)
	r.kobo(r.dev, lookDay(10, 10, 0), "ReadyToRead", "", 0)
	r.library("never opened there", "reading", 0.2)
	r.readsOn("never opened there", "a4 web", "")
	if _, _, at := r.asks(r.dev); at.Before(lookDay(10, 10, 0)) { // a Kobo keeps its own state over an older one
		t.Errorf("the Kobo gets a state from %v, older than its own", at)
	}

	r.kobo(r.dev, lookDay(10, 11, 0), "Reading", "a4", 1)
	r.kobo(r.dev, lookDay(10, 12, 0), "ReadyToRead", "a0", 1)
	r.library("marked unread", "want", nil)
}

// Nor does it when the book was read on another Kobo, however often it says so.
func TestUnreadFromTheOtherKobo(t *testing.T) {
	r := newSharer(t).reading()
	other := &fakeKobo{e: r.env, dev: r.device("Clara")}
	other.wipe()
	r.status("want", lookDay(1, 8, 0))
	other.sync()
	r.kobo(other.dev, lookDay(9, 9, 0), "ReadyToRead", "", 0)
	r.kobo(r.dev, lookDay(10, 9, 0), "Reading", "a5", 30)
	r.kobo(r.dev, lookDay(11, 9, 0), "Finished", "b9", 60)
	r.library("finished", "read", 1.0)
	for h := 10; h < 12; h++ {
		r.kobo(other.dev, lookDay(11, h, 0), "ReadyToRead", "", 0)
		r.library("still unread there", "read", 1.0)
	}

	other.sync() // it gets the Finished
	r.kobo(other.dev, lookDay(11, 13, 0), "ReadyToRead", "", 0)
	r.library("marked unread there", "want", nil)
}

// The same when it was finished on the other Kobo without a place.
func TestUnreadAfterAFinishWithoutAPlace(t *testing.T) {
	r := newSharer(t).reading()
	other := &fakeKobo{e: r.env, dev: r.device("Clara")}
	other.wipe()
	r.status("want", lookDay(1, 8, 0))
	other.sync()
	r.kobo(other.dev, lookDay(9, 9, 0), "ReadyToRead", "", 0)
	r.kobo(r.dev, lookDay(11, 9, 0), "Finished", "", 0)
	r.library("finished", "read", 1.0)
	r.kobo(other.dev, lookDay(11, 10, 0), "ReadyToRead", "", 0)
	r.library("still unread there", "read", 1.0)
	r.kobo(r.dev, lookDay(11, 11, 0), "ReadyToRead", "", 0)
	r.library("marked unread where it was finished", "want", nil)
}

// Progress taken over from Hardcover is where the web reader opens. The first
// page turned there ends its guard, even one behind it: it was gone to.
func TestWebAndTheHardcoverSeed(t *testing.T) {
	r := newSharer(t).reading()
	r.exec("UPDATE reading_states SET progress = 0.75, progress_seed = 0.75, updated_at = ? WHERE book_id = ?", lookDay(9, 9, 0).UTC(), r.b.ID)
	r.readsOn("from Hardcover", "b5 kobo", "")
	r.kobo(r.dev, lookDay(10, 8, 0), "Reading", "a0", 1) // opened at its start
	r.readsOn("a Kobo behind it", "b5 kobo", "")
	r.library("a Kobo behind it", "reading", 0.75)

	r.web("window-1", lookDay(10, 9, 0), "b4", 60)
	r.library("one back", "reading", 0.7)
	r.readsOn("one back", "b4 web", "")
	if n := r.id("SELECT COUNT(*) FROM reading_states WHERE progress_seed IS NOT NULL"); n != 0 {
		t.Error("the guard is still on")
	}
}

// Times: reading around midnight counts on both days; a clock ahead does not
// lock the book, neither the Kobo's nor the web window's.
func TestReadingTimes(t *testing.T) {
	r := newSharer(t).reading()
	r.web("window-1", lookDay(10, 23, 50), "a2", 600)
	r.web("window-1", lookDay(11, 0, 10), "a3", 1800)
	r.expectLog("midnight", "10 10 min", "11 20 min", "11 30-45 pages")

	r = newSharer(t).reading()
	now := time.Now().Truncate(time.Second)
	r.kobo(r.dev, now.Add(8*time.Minute), "Reading", "a2", 5) // within what is believed
	r.web("window-1", now, "a4", 60)
	r.readsOn("a Kobo's clock ahead", "a4 web", "")
	r.koboOpens("a Kobo's clock ahead", r.dev, now.Add(8*time.Minute), "Reading", "a4", true)

	r = newSharer(t).reading()
	r.web("window-1", now.Add(3*time.Hour), "a4", 60)
	if at := r.places().Place.At; at.After(time.Now()) {
		t.Errorf("a place from the future: %v", at)
	}
	r.kobo(r.dev, time.Now().Add(time.Second), "Reading", "a5", 5)
	r.readsOn("a window's clock ahead", "a5 kobo", "")
}

// The book was replaced by another file: what the window read counts, but its
// sentence is nowhere. A place from before is found by its percentage.
func TestPlacesInAReplacedBook(t *testing.T) {
	r := newSharer(t).reading()
	r.web("window-1", lookDay(10, 9, 0), "b4", 60)
	if err := r.tryWeb("window-1", lookDay(10, 9, 5), "x4", 360); err != nil {
		t.Fatal(err)
	}
	r.readsOn("a file that is gone", "b4 web", "")
	r.minutes("a file that is gone", 0, 6, 0)
	r.exec("UPDATE kobo_reading SET location = replace(location, 'b.html', 'old.html')")
	r.exec("UPDATE reading_places SET file = 'OEBPS/old.html'")
	r.readsOn("an old place", "b4 web", "")
}

// One session is one window on one book.
func TestSessionOfAnotherBook(t *testing.T) {
	r := newSharer(t).reading()
	r.web("window-1", lookDay(10, 9, 0), "a1", 60)
	r.b = r.addBook(bookSpec{Title: "Other"})
	if err := r.tryWeb("window-1", lookDay(10, 9, 0), "a1", 60); !errors.Is(err, readertype.ErrInvalid) {
		t.Errorf("%v, want invalid", err)
	}
	if n := r.id("SELECT COUNT(*) FROM kobo_reading WHERE book_id = ?", r.b.ID); n != 0 {
		t.Error("the refused report left something behind")
	}
}

// The web's place goes to a Kobo with its next sync, once, and again after it
// was read on; a lost answer is sent again. A look is not sent.
func TestWebPlaceInASync(t *testing.T) {
	r := newSharer(t).reading()
	k := &fakeKobo{e: r.env, dev: r.dev}
	k.wipe()
	k.sync()
	r.kobo(r.dev, lookDay(10, 9, 0), "Reading", "a2", 5)
	states := func(entries []map[string]any) (out []string) {
		for _, en := range entries {
			if v, ok := en["ChangedReadingState"]; ok {
				st, place, at := stateOf(t, get(v, "ReadingState"))
				out = append(out, fmt.Sprintf("%s %s %s", st, place, at.In(time.Local).Format("02 15:04:05")))
			}
		}
		return out
	}
	check := func(label string, entries []map[string]any, want ...string) {
		t.Helper()
		if got := states(entries); !slices.Equal(got, want) {
			t.Errorf("%s: states %q, want %q", label, got, want)
		}
	}
	check("read on the Kobo", k.sync())
	r.web("window-1", lookDay(10, 10, 0), "a4", 600)
	check("lost", k.lose(), "Reading a4 10 10:00:00")
	check("read on", k.sync(), "Reading a4 10 10:00:00")
	check("nothing new", k.sync())
	r.web("window-1", lookDay(10, 10, 5), "a5", 900)
	check("read on again", k.sync(), "Reading a5 10 10:05:00")
	r.kobo(r.dev, lookDay(10, 11, 0), "Reading", "a6", 9)
	check("read on the Kobo again", k.sync())

	// A new Kobo gets it with the book, and only once.
	r.web("window-1", lookDay(10, 12, 0), "a8", 960)
	n := r.kobo2("Clara")
	first := n.sync()
	st, place, _ := stateOf(t, get(entry(first, "NewEntitlement", r.b.UUID), "ReadingState"))
	if st != "Reading" || place != "a8" {
		t.Errorf("a new Kobo starts %s at %q, want Reading at a8", st, place)
	}
	check("a new Kobo", append(first, n.sync()...))

	r.status("read", lookDay(11, 9, 0))
	k.sync()
	r.web("window-2", lookDay(12, 9, 0), "a1", 120)
	check("a look into a read book", k.sync())
}

func (r *sharer) kobo2(name string) *fakeKobo { return r.env.kobo(name) }

// The Kobo that was given a finished book back as being read, from the web
// reader, finishes it again. One that never got it only repeats itself.
func TestFinishAfterAPlaceFromTheWeb(t *testing.T) {
	setup := func(t *testing.T) (*sharer, *fakeKobo) {
		r := newSharer(t).reading()
		k := &fakeKobo{e: r.env, dev: r.dev}
		k.wipe()
		k.sync()
		r.kobo(r.dev, lookDay(5, 9, 0), "Finished", "b9", 60)
		r.exec("DELETE FROM review_items")
		r.status("reading", lookDay(9, 9, 0))
		r.web("window-1", lookDay(10, 9, 0), "a4", 600)
		return r, k
	}
	t.Run("got it", func(t *testing.T) {
		r, k := setup(t)
		k.round() // on the way; the Kobo reports before its next sync
		r.kobo(r.dev, lookDay(12, 9, 0), "Finished", "b8", 160)
		r.library("finished", "read", 1.0)
		if n := r.count(review.KindRate); n != 1 {
			t.Errorf("%d rating prompts, want 1", n)
		}
	})
	t.Run("lost", func(t *testing.T) {
		r, k := setup(t)
		k.lose()
		r.kobo(r.dev, lookDay(12, 9, 0), "Finished", "b9", 60)
		r.library("only repeated", "reading", 0.2)
		r.readsOn("only repeated", "a4 web", "")
	})
}

// A page without a sentence to name: the share of the file is the place, and
// the Kobo gets the sentence nearest to it. In a book without any the Kobo is
// not sent anywhere: without a name it would open the book at its start.
func TestPlacesWithoutSentences(t *testing.T) {
	page := func(share float64) func(*WebReport) {
		return func(w *WebReport) { w.Span, w.Share = "", share }
	}
	r := newSharer(t).reading()
	r.kobo(r.dev, lookDay(10, 9, 0), "Reading", "a2", 5)
	r.web("window-1", lookDay(10, 10, 0), "b0", 60, page(0.5))
	p := r.places().Place
	if p == nil || p.File != "OEBPS/b.html" || p.Span != "" || p.Share == nil || *p.Share != 0.5 || p.Percent == nil || *p.Percent != 75 {
		t.Fatalf("place %+v, want half way through b, 75 %%", p)
	}
	r.koboOpens("a picture page", r.dev, lookDay(10, 9, 0), "Reading", "b5", true)

	r = newSharer(t).reading()
	r.putFile(r.b.ID, "kepub", "books/"+r.b.UUID+"/book.kepub.epub", plainKepub())
	k := &fakeKobo{e: r.env, dev: r.dev}
	k.wipe()
	k.sync()
	r.kobo(r.dev, lookDay(10, 9, 0), "Reading", "a2", 5)
	r.web("window-1", lookDay(10, 10, 0), "b0", 60, page(0.5))
	r.library("no names", "reading", 0.75)
	r.koboOpens("no names", r.dev, lookDay(10, 9, 0), "Reading", "", false)
	if got := what(k.sync()); len(got) != 0 {
		t.Errorf("the Kobo was sent %v, want nothing", got)
	}
}

// Kobos name files of a book they have not opened yet in their own way.
func TestPagePath(t *testing.T) {
	for in, want := range map[string]string{
		"OEBPS/Text/a.xhtml":                      "OEBPS/Text/a.xhtml",
		"0d3b-11!OEBPS!Text/a.xhtml":              "OEBPS/Text/a.xhtml",
		"0d3b-11!!a.xhtml":                        "a.xhtml",
		"index_split_012.html":                    "index_split_012.html",
		"file:///mnt/onboard/b.kepub!OPS!c1.html": "OPS/c1.html",
	} {
		if got := pagePath(in); got != want {
			t.Errorf("%q is %q, want %q", in, got, want)
		}
	}
}

// Percentages the way the owner's Kobo showed them (Libra 2, 2026-12-22).
func TestWholePercent(t *testing.T) {
	for in, want := range map[float64]float64{0: 0, 0.12247: 12, 0.12694: 12, 0.13553: 13, 0.29: 29, 0.57: 57, 0.999: 99, 1: 99} {
		if got := *wholePercent(in); got != want {
			t.Errorf("%v is %v %%, want %v", in, got, want)
		}
	}
}

// plainKepub is spanKepub without the sentences' names.
func plainKepub() []byte {
	return epubtest.Zip(map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OEBPS/c.opf"/></rootfiles></container>`,
		"OEBPS/c.opf":            `<package><manifest><item id="a" href="a.html"/><item id="b" href="b.html"/></manifest><spine><itemref idref="a"/><itemref idref="b"/></spine></package>`,
		"OEBPS/a.html":           "<p>A page of plain text.</p>", "OEBPS/b.html": "<p>A page of plain text.</p>"})
}
