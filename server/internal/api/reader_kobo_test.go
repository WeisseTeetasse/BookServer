package api

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/kobosim"
	"bookserver/internal/offline"
)

// A place goes from the web reader to a Kobo and back, to the same sentence:
// the whole server, and the pretend Kobo asking like a real one.
func TestPlaceFromWebToKoboAndBack(t *testing.T) {
	offline.Watch(t)
	e := newAPIEnv(t)
	book := e.uploadChapters("Two Lamps", 100)
	base := fmt.Sprintf("/api/reader/%d/place", book.Id)
	seconds := 0
	web := func(file, span string, finished bool) ReaderPlaces {
		t.Helper()
		seconds += 360
		var p ReaderPlaces
		e.must(200, "PUT", base, map[string]any{"session": "window-1", "at": time.Now().UTC(), "file": "OEBPS/" + file + ".xhtml", "span": span,
			"page": 1, "pages": 9, "seconds": seconds, "lookup": false, "lookupSeconds": 0, "finished": finished}, &p)
		return p
	}
	webOpens := func(label, file, span string, from ReadingSource) {
		t.Helper()
		var p ReaderPlaces
		e.must(200, "GET", base, nil, &p)
		if p.Place == nil || p.Place.File != "OEBPS/"+file+".xhtml" || p.Place.Span != span || p.Place.From != from {
			t.Errorf("%s: the web reader opens at %+v, want %s %s from %s", label, p.Place, file, span, from)
		}
	}
	// Whole seconds are all a Kobo's clock tells; a place must be from a later one.
	nextSecond := func() { time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second))) }

	dev, err := kobosim.NewDevice("Mock Kobo", t.TempDir(), e.ts.URL, &kobosim.Log{})
	if err != nil {
		t.Fatal(err)
	}
	sim := kobosim.New(dev)
	run := func(cmd, want string) {
		t.Helper()
		out, err := sim.Exec(cmd, "you")
		if err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
		if want != "" && !strings.Contains(strings.Join(out, "\n"), want) {
			t.Errorf("%s: %q, want %q", cmd, out, want)
		}
	}
	koboAt := func(label, place string) {
		t.Helper()
		if b := sim.Status().State.ByN(1); b.Place != place {
			t.Errorf("%s: the Kobo is at %q, want %q", label, b.Place, place)
		}
	}

	run("sync", "")
	run("open 1", `"Two Lamps" is open at 0%.`)
	run("turn 10", "is at 9%.") // sentence 18 begins at 9.92 %
	run("close 6", "")
	koboAt("read on the Kobo", "OEBPS/one.xhtml#kobo.18.1")
	webOpens("read on the Kobo", "one", "kobo.18.1", ReadingSourceKobo)

	// Web to Kobo: it asks, and yes goes to the very sentence.
	nextSecond()
	web("one", "kobo.57.1", false)
	run("open 1", "is at 9% here. Go to the newer place at 29%?")
	run("yes", "is at 29%.")
	koboAt("yes", "OEBPS/one.xhtml#kobo.57.1")
	run("close 1", "")
	webOpens("back from the Kobo", "one", "kobo.57.1", ReadingSourceKobo)

	// Through a sync instead: the Kobo is not moved, opening it asks.
	nextSecond()
	web("two", "kobo.3.1", false)
	run("sync", "")
	koboAt("synced", "OEBPS/one.xhtml#kobo.57.1")
	run("open 1", "Go to the newer place at 51%?")
	// No, and closed without a page turned: the web's place stays, and the Kobo
	// asks again.
	run("no", "is at 29%.")
	nextSecond()
	run("close", "")
	webOpens("no, and closed", "two", "kobo.3.1", ReadingSourceWeb)
	run("open 1", "Go to the newer place at 51%?")
	// No, and a page turned: the Kobo's place wins.
	run("no", "")
	run("turn", "is at 29%.")
	nextSecond()
	run("close 1", "")
	at := strings.TrimPrefix(sim.Status().State.ByN(1).Place, "OEBPS/one.xhtml#")
	if at != "kobo.58.1" {
		t.Errorf("a page further is %q, want kobo.58.1", at)
	}
	webOpens("no, and turned a page", "one", at, ReadingSourceKobo)
	run("open 1", "is open at 29%.")
	run("close", "")

	// Finished in the web reader: the Kobo has it as finished with the next sync.
	nextSecond()
	web("two", "kobo.100.1", true)
	run("sync", "")
	if b := sim.Status().State.ByN(1); b.Status != "Finished" {
		t.Errorf("the Kobo has the book as %s, want Finished", b.Status)
	}
	var b Book
	e.must(200, "GET", fmt.Sprintf("/api/books/%d", book.Id), nil, &b)
	if b.Status != "read" {
		t.Errorf("the library has the book as %s, want read", b.Status)
	}
	if lines := sim.Log.Last(0); slices.ContainsFunc(lines, func(l kobosim.Line) bool { return l.Level == "error" }) {
		t.Errorf("the pretend Kobo had problems: %+v", lines)
	}
}
