package hardcover

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/kobo"
)

// koboReports wires a Kobo to the fixture as the server does and returns a
// function that sends one report for book 1 (parts of its JSON).
func (f *syncFixture) koboReports(t *testing.T) func(at time.Time, parts string) {
	t.Helper()
	svc := &kobo.Service{Store: f.st, Paths: config.NewPaths(t.TempDir()), ReadingChanged: f.svc.PushReading}
	dev, err := svc.CreateDevice(t.Context(), "Libra")
	if err != nil {
		t.Fatal(err)
	}
	h := svc.Handler(kobo.Prefix)
	return func(at time.Time, parts string) {
		t.Helper()
		body := fmt.Sprintf(`{"ReadingStates":[{"EntitlementId":"u1","LastModified":%q,%s}]}`, at.UTC().Format(time.RFC3339), parts)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, kobo.Prefix+dev.Token+"/v1/library/u1/state", strings.NewReader(body)))
		if w.Code != 200 {
			t.Fatalf("Kobo report: %d %s", w.Code, w.Body)
		}
		f.drainDue(t)
	}
}

// Pass-4 review, finding 3: a book read again on the Kobo, whose reports
// bring no bookmark at first, never reaches Hardcover as being read at 100 %.
func TestKoboRereadSendsNoOldProgress(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 1, 100, 200)
	f.shelve(t, 100, hcEntry{status: 2, started: "2026-12-01", at: t0})
	send := f.koboReports(t)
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

	send(at, `"StatusInfo":{"Status":"Reading","TimesStartedReading":1},"CurrentBookmark":{"ProgressPercent":40}`)
	pages("reading", 2, 80)
	send(at.Add(time.Hour), `"StatusInfo":{"Status":"Finished","TimesStartedReading":1},"CurrentBookmark":{"ProgressPercent":100}`)
	pages("finished", 3, nil)
	send(at.Add(2*time.Hour), `"StatusInfo":{"Status":"Reading","TimesStartedReading":2}`)
	pages("opened again", 2, nil)
	writes := f.mutations()
	send(at.Add(3*time.Hour), `"Statistics":{"SpentReadingMinutes":7}`)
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
	send(at, `"StatusInfo":{"Status":"Reading"},"CurrentBookmark":{"ProgressPercent":60}`)
	send(at.Add(time.Hour), `"StatusInfo":{"Status":"ReadyToRead"}`)
	send(at.Add(2*time.Hour), `"StatusInfo":{"Status":"Reading"}`)
	execSQL(t, f.st, `UPDATE hc_user_books SET progress = 0.6, progress_pages = 120 WHERE hc_book_id = 100 AND status = 'reading'`)
	if ids, err := f.svc.SeedProgress(t.Context(), 0, DefaultSyncSettings()); err != nil || len(ids) != 0 {
		t.Errorf("seeded books %v (%v), want none", ids, err)
	}
	if l := f.lib(t, 1); l.status != "reading" || l.progress.Valid {
		t.Errorf("library %q at %v, want reading without progress", l.status, l.progress)
	}
}
