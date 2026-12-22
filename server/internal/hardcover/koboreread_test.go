package hardcover

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/kobo"
	"bookserver/internal/review"
	"bookserver/internal/store/dbq"
)

// koboReports wires a Kobo to the fixture as the server does and returns a
// function that sends one report for book 1 (parts of its JSON).
func (f *syncFixture) koboReports(t *testing.T) func(at time.Time, parts string) {
	t.Helper()
	send, _ := f.koboWithReview(t)
	return send
}

// koboWithReview is koboReports with the review queue; reread says yes to the
// question whether book 1 is being read again.
func (f *syncFixture) koboWithReview(t *testing.T) (send func(at time.Time, parts string), reread func()) {
	t.Helper()
	q := &review.Queue{Store: f.st}
	svc := &kobo.Service{Store: f.st, Paths: config.NewPaths(t.TempDir()), ReadingChanged: f.svc.PushReading, Review: q}
	q.Register(review.KindReread, svc.RereadKind())
	dev, err := svc.CreateDevice(t.Context(), "Libra")
	if err != nil {
		t.Fatal(err)
	}
	h := svc.Handler(kobo.Prefix)
	send = func(at time.Time, parts string) {
		t.Helper()
		body := fmt.Sprintf(`{"ReadingStates":[{"EntitlementId":"u1","LastModified":%q,%s}]}`, at.UTC().Format(time.RFC3339), parts)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, kobo.Prefix+dev.Token+"/v1/library/u1/state", strings.NewReader(body)))
		if w.Code != 200 {
			t.Fatalf("Kobo report: %d %s", w.Code, w.Body)
		}
		f.drainDue(t)
	}
	reread = func() {
		t.Helper()
		items, err := f.st.RQ.ListReviewItemsByKind(t.Context(), dbq.ListReviewItemsByKindParams{Kinds: []string{review.KindReread}, Limit: 10})
		if err != nil || len(items) != 1 || items[0].BookID != 1 {
			t.Fatalf("questions %+v (%v), want one about book 1", items, err)
		}
		if _, err := q.Resolve(t.Context(), items[0].ID, kobo.ActionReread, nil); err != nil {
			t.Fatal(err)
		}
		f.drainDue(t)
	}
	return send, reread
}

// Pass-4 review, finding 3: a book read again on the Kobo, whose reports
// bring no bookmark at first, never reaches Hardcover as being read at 100 %.
func TestKoboRereadSendsNoOldProgress(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 2, started: "2026-12-01", at: t0})
	send, reread := f.koboWithReview(t)
	at := time.Now().Add(-10 * time.Hour)
	pages := func(label string, status int, want any) {
		t.Helper()
		ub := f.remote(100)
		var got any
		for _, rd := range ub.Reads {
			if (rd.Finished == nil || *rd.Finished == "") && rd.Pages != nil {
				got = *rd.Pages
			}
		}
		if ub.Status != status || got != want {
			t.Errorf("%s: Hardcover status %d, open read at page %v, want %d at %v", label, ub.Status, got, status, want)
		}
	}

	send(at, `"StatusInfo":{"Status":"Reading","TimesStartedReading":1},"CurrentBookmark":{"ProgressPercent":40},"Statistics":{"SpentReadingMinutes":100}`)
	pages("reading", 2, 80)
	send(at.Add(time.Hour), `"StatusInfo":{"Status":"Finished","TimesStartedReading":1},"CurrentBookmark":{"ProgressPercent":100}`)
	pages("finished", 3, nil)
	writes := f.mutations()
	send(at.Add(2*time.Hour), `"StatusInfo":{"Status":"Reading","TimesStartedReading":2},"Statistics":{"SpentReadingMinutes":140}`)
	pages("only a look", 3, nil)
	if n := f.mutations() - writes; n != 0 {
		t.Errorf("a look: %d writes to Hardcover, want 0", n)
	}
	reread()
	pages("read again", 2, nil)
	writes = f.mutations()
	send(at.Add(3*time.Hour), `"Statistics":{"SpentReadingMinutes":147}`)
	pages("only reading time", 2, nil)
	if n := f.mutations() - writes; n != 0 {
		t.Errorf("reading time alone: %d writes to Hardcover, want 0", n)
	}
	send(at.Add(4*time.Hour), `"CurrentBookmark":{"ProgressPercent":5}`)
	pages("first bookmark", 2, 10)
}

// Progress is taken over from Hardcover only for a book no Kobo has reported
// progress for. A new reading clears the Kobo's progress; what Hardcover has
// left from the last reading must not come back for it.
func TestKoboRereadIsNotSeeded(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	send := f.koboReports(t)
	at := time.Now().Add(-10 * time.Hour)
	send(at, `"StatusInfo":{"Status":"Reading"},"CurrentBookmark":{"ProgressPercent":60},"Statistics":{"SpentReadingMinutes":100}`)
	send(at.Add(time.Hour), `"StatusInfo":{"Status":"ReadyToRead"}`)
	send(at.Add(2*time.Hour), `"StatusInfo":{"Status":"Reading"},"Statistics":{"SpentReadingMinutes":110}`)
	execSQL(t, f.st, `UPDATE hc_user_books SET progress = 0.6, progress_pages = 120 WHERE hc_book_id = 100 AND status = 'reading'`)
	if ids, err := f.svc.SeedProgress(t.Context(), 0, DefaultSyncSettings()); err != nil || len(ids) != 0 {
		t.Errorf("seeded books %v (%v), want none", ids, err)
	}
	if l := f.lib(t, 1); l.status != "reading" || l.progress.Valid {
		t.Errorf("library %q at %v, want reading without progress", l.status, l.progress)
	}
}

// A book marked read on Hardcover, whose Finished the Kobo has, is read again
// on the Kobo: Hardcover hears nothing of a look, and gets Reading without the
// 100 % the Kobo had before once it is said to be a reread.
func TestKoboRereadOfBookReadOnHardcover(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 2, started: "2026-12-01", at: t0})
	send, reread := f.koboWithReview(t)
	at := time.Now().Add(-10 * time.Hour)
	send(at, `"StatusInfo":{"Status":"Reading","TimesStartedReading":1},"CurrentBookmark":{"ProgressPercent":100},"Statistics":{"SpentReadingMinutes":100}`)
	f.onHardcover(100, func(ub *fakeUB) { f.shelf.setStatus(ub, 3) })
	f.refresh(t)
	f.drainDue(t)
	if l := f.lib(t, 1); l.status != "read" {
		t.Fatalf("after Hardcover's Read: library %q", l.status)
	}
	execSQL(t, f.st, `INSERT INTO kobo_device_books (device_id, book_uuid, version, archived, kobo_status, synced_at)
		SELECT id, 'u1', 'v', 0, 'Finished', ? FROM kobo_devices`, t0)

	open := func(label string, want any) {
		t.Helper()
		ub := f.remote(100)
		var got any
		for _, rd := range ub.Reads {
			if (rd.Finished == nil || *rd.Finished == "") && rd.Pages != nil {
				got = *rd.Pages
			}
		}
		if l := f.lib(t, 1); ub.Status != 2 || got != want || l.status != "reading" {
			t.Errorf("%s: Hardcover status %d, open read at page %v, library %q; want 2 at %v, reading", label, ub.Status, got, l.status, want)
		}
	}
	send(at.Add(2*time.Hour), `"StatusInfo":{"Status":"Reading","TimesStartedReading":1},"Statistics":{"SpentReadingMinutes":140}`)
	if l, ub := f.lib(t, 1), f.remote(100); l.status != "read" || ub.Status != 3 {
		t.Errorf("a look: library %q, Hardcover status %d, want read and 3", l.status, ub.Status)
	}
	reread()
	open("read again", nil)
	send(at.Add(3*time.Hour), `"Statistics":{"SpentReadingMinutes":147}`)
	open("only reading time", nil)
	send(at.Add(4*time.Hour), `"CurrentBookmark":{"ProgressPercent":5}`)
	open("first bookmark", 10)
	if n := f.called("BookServerInsertUserBook"); n != 0 {
		t.Errorf("%d new shelf entries, want 0", n)
	}
}

// Read again and finished on the Kobo before anybody said it was a reread:
// Hardcover gets a second read, and the first one keeps its dates.
func TestKoboRereadFinishedBeforeTheAnswer(t *testing.T) {
	f := newSyncFixture(t)
	f.readOnBothSides(t) // 2 to 20 November
	send, reread := f.koboWithReview(t)
	day := func(d, h int) time.Time { return time.Date(2026, 12, d, h, 0, 0, 0, time.Local) }
	execSQL(t, f.st, "UPDATE books SET added_at = ?", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	execSQL(t, f.st, "UPDATE kobo_devices SET created_at = ?", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	send(day(3, 15), `"StatusInfo":{"Status":"Reading","TimesStartedReading":1},"CurrentBookmark":{"ProgressPercent":50},"Statistics":{"SpentReadingMinutes":100}`)
	send(day(5, 15), `"StatusInfo":{"Status":"Finished","TimesStartedReading":1},"CurrentBookmark":{"ProgressPercent":100},"Statistics":{"SpentReadingMinutes":200}`)
	if n := f.mutations(); n != 0 {
		t.Errorf("%d writes to Hardcover before the answer, want 0", n)
	}
	reread()
	var got []string
	for _, rd := range f.remote(100).Reads {
		s, e := "-", "-"
		if rd.Started != nil {
			s = *rd.Started
		}
		if rd.Finished != nil {
			e = *rd.Finished
		}
		got = append(got, s+" to "+e)
	}
	slices.Sort(got)
	if want := []string{"2026-11-02 to 2026-11-20", "2026-12-03 to 2026-12-05"}; !slices.Equal(got, want) {
		t.Errorf("reads on Hardcover %q, want %q", got, want)
	}
	if ub := f.remote(100); ub.Status != 3 {
		t.Errorf("Hardcover status %d, want 3", ub.Status)
	}
	sent := f.mutations()
	f.refresh(t)
	f.drainDue(t)
	if n := f.mutations() - sent; n != 0 {
		t.Errorf("%d more writes after a refresh, want none", n)
	}
	if l := f.lib(t, 1); l.status != "read" || localDate(l.started) != "2026-12-03" || localDate(l.finished) != "2026-12-05" {
		t.Errorf("library %q from %s to %s after a refresh, want read from 2026-12-03 to 2026-12-05", l.status, localDate(l.started), localDate(l.finished))
	}
}

// Marked as being read on Hardcover, the looks since the start there count.
func TestReadingOnHardcoverCountsTheLooks(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 1, at: t0})
	f.syncNow(t, 1)
	send := f.koboReports(t)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 15, 0, 0, 0, time.Local) }
	execSQL(t, f.st, "UPDATE kobo_devices SET created_at = ?", day(1).UTC())
	for i, d := range []int{8, 9, 10} {
		send(day(d), fmt.Sprintf(`"StatusInfo":{"Status":"Reading"},"Statistics":{"SpentReadingMinutes":%d}`, 4*(i+1)))
	}
	f.onHardcover(100, func(ub *fakeUB) {
		f.shelf.setStatus(ub, 2)
		f.shelf.open(ub).Started = ptr("2026-12-09")
	})
	f.refresh(t)
	f.drainDue(t)
	if l := f.lib(t, 1); l.status != "reading" {
		t.Fatalf("library %q, want reading", l.status)
	}
	var minutes, held int
	if err := f.st.R.QueryRow(`SELECT (SELECT COALESCE(SUM(minutes), 0) FROM reading_log), (SELECT COUNT(*) FROM kobo_looks)`).Scan(&minutes, &held); err != nil {
		t.Fatal(err)
	}
	if minutes != 8 || held != 0 {
		t.Errorf("%d minutes counted and %d looks held, want the 8 since 9 December and none", minutes, held)
	}
}
