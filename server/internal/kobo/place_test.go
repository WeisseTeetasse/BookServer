package kobo

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// spanKepub is a KEPUB of two files of the same size with 10 spans each.
func spanKepub() []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(n, s string) {
		w, _ := zw.Create(n)
		w.Write([]byte(s))
	}
	var page strings.Builder
	for n := range 10 {
		fmt.Fprintf(&page, `<span class="koboSpan" id="kobo.%d.1">x</span>`, n)
	}
	add("META-INF/container.xml", `<container><rootfiles><rootfile full-path="OEBPS/c.opf"/></rootfiles></container>`)
	add("OEBPS/c.opf", `<package><manifest><item id="a" href="a.html"/><item id="b" href="b.html"/></manifest><spine><itemref idref="a"/><itemref idref="b"/></spine></package>`)
	add("OEBPS/a.html", page.String())
	add("OEBPS/b.html", page.String())
	zw.Close()
	return buf.Bytes()
}

// A percentage without a place (taken over from Hardcover) goes to the Kobo
// with the place worked out from the book: without one the Kobo opens the
// book at its start (owner's Kobo, 2026-12-19).
func TestProgressGetsItsPlace(t *testing.T) {
	e := newEnv(t)
	add := func(title, status string, progress float64) seeded {
		b := e.addBook(bookSpec{Title: title, Status: status, Progress: progress})
		e.putFile(b.ID, "kepub", "books/"+b.UUID+"/book.kepub.epub", spanKepub())
		return b
	}
	a := add("Seeded", "reading", 0.75)
	e.exec("UPDATE reading_states SET progress_seed = progress WHERE book_id = ?", a.ID)
	start, read, broken := add("Not begun", "reading", 0), add("Read", "read", 1), add("Broken file", "reading", 0.5)
	if err := os.WriteFile(filepath.Join(e.paths.Root, "books", broken.UUID, "book.kepub.epub"), []byte("no zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	dev := e.device("Libra")
	entries, _, _ := e.sync(dev, "")
	bookmark := func(b seeded) any {
		return get(entry(entries, "NewEntitlement", b.UUID), "ReadingState", "CurrentBookmark")
	}
	check := func(label string, bm any) {
		t.Helper()
		if get(bm, "ProgressPercent") != 75.0 || get(bm, "ContentSourceProgressPercent") != 50.0 ||
			get(bm, "Location", "Source") != "OEBPS/b.html" || get(bm, "Location", "Type") != "KoboSpan" || get(bm, "Location", "Value") != "kobo.5.1" {
			t.Errorf("%s: %v", label, bm)
		}
	}
	check("first sync", bookmark(a))
	for _, b := range []seeded{start, read, broken} {
		if bm := bookmark(b); bm == nil || get(bm, "Location") != nil {
			t.Errorf("%s: %v", b.Title, bm)
		}
	}
	if get(bookmark(broken), "ProgressPercent") != 50.0 {
		t.Errorf("broken file lost its percentage: %v", bookmark(broken))
	}

	// The Kobo asking for the state gets the same.
	state := func() any {
		t.Helper()
		_, body := e.do("GET", e.base(dev)+"/v1/library/"+a.UUID+"/state", "")
		var states []map[string]any
		if err := json.Unmarshal(body, &states); err != nil || len(states) != 1 {
			t.Fatalf("state: %v %s", err, body)
		}
		return get(states[0], "CurrentBookmark")
	}
	check("state", state())

	// A place a Kobo reported itself is never replaced.
	e.exec("UPDATE reading_states SET progress_seed = NULL WHERE book_id = ?", a.ID)
	e.exec(`INSERT INTO kobo_reading (book_id, device_id, status, progress_percent, content_percent, location, times_started, last_modified)
		VALUES (?, ?, 'Reading', 80, 60, '{"Value":"kobo.6.9","Type":"KoboSpan","Source":"OEBPS/b.html"}', 1, '2026-12-19 10:00:00+00:00')`, a.ID, dev.ID)
	if bm := state(); get(bm, "Location", "Value") != "kobo.6.9" || get(bm, "ContentSourceProgressPercent") != 60.0 {
		t.Errorf("the Kobo's own place: %v", bm)
	}
}
