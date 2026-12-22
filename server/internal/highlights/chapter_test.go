package highlights

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// chapterBook has a part page and chapter 1 (two files), chapter 2 with a
// section inside its file, and a page before the first entry.
func chapterBook(t *testing.T) string {
	page := func(second string) string {
		return `<html xmlns="http://www.w3.org/1999/xhtml"><body><p><span class="koboSpan" id="kobo.1.1">First sentence here.</span></p>` +
			`<h2 id="` + second + `"><span class="koboSpan" id="kobo.2.1">Second one there.</span></h2></body></html>`
	}
	span := func(s string) string { return `<span class="koboSpan" id="kobo.1.1">` + s + `</span>` }
	return writeZip(t, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
		"OEBPS/content.opf": `<package><manifest><item id="z" href="front.xhtml"/><item id="a" href="ch1_split_000.xhtml"/><item id="b" href="ch1_split_001.xhtml"/>` +
			`<item id="c" href="ch2.xhtml"/><item id="nav" href="nav.xhtml" properties="nav"/></manifest>` +
			`<spine><itemref idref="z"/><itemref idref="a"/><itemref idref="b"/><itemref idref="c"/></spine></package>`,
		"OEBPS/front.xhtml":         page("x"),
		"OEBPS/ch1_split_000.xhtml": page("x"),
		"OEBPS/ch1_split_001.xhtml": page("x"),
		"OEBPS/ch2.xhtml":           page("sec"),
		// Chapter 2 is listed first, as some books do with single pages.
		"OEBPS/nav.xhtml": `<html xmlns:epub="http://www.idpf.org/2007/ops"><body><nav epub:type="toc"><ol>` +
			`<li><a href="ch2.xhtml">` + span("Two: The Storm") + `</a><ol><li><a href="ch2.xhtml#sec">` + span("After the Storm") + `</a></li></ol></li>` +
			`<li><a href="ch1_split_000.xhtml">` + span("Part One") + `</a><ol><li><a href="ch1_split_000.xhtml">` + span("One: Loyalties") + `</a></li></ol></li>` +
			`<li><a href="ch1_split_001.xhtml">ch1_split_001.xhtml</a></li>` +
			`</ol></nav></body></html>`,
	})
}

func TestChapterTitles(t *testing.T) {
	ctx := context.Background()
	e := hlSetup(t)
	addBook := func(id int64) {
		t.Helper()
		data, err := os.ReadFile(chapterBook(t))
		if err != nil {
			t.Fatal(err)
		}
		rel := filepath.Join("books", "chapters.kepub.epub")
		p := filepath.Join(e.s.Paths.Root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.W.Exec(`INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES (?, 'kepub', ?, 1, 'sha-c', ?)`,
			id, rel, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	title := func(koboID string) string {
		t.Helper()
		var s string
		if err := e.st.R.QueryRow(`SELECT COALESCE(chapter_title, '') FROM annotations WHERE kobo_id = ?`, koboID).Scan(&s); err != nil {
			t.Fatal(koboID, err)
		}
		return s
	}
	anns := []kann{
		{id: "front", file: "OEBPS/front.xhtml", chapter: "OEBPS/front.xhtml", startPath: `span#kobo\.1\.1`},
		{id: "first", file: "OEBPS/ch1_split_000.xhtml", chapter: "OEBPS/ch1_split_000.xhtml", startPath: `span#kobo\.1\.1`},
		{id: "split", file: "OEBPS/ch1_split_001.xhtml", chapter: "ch1_split_001.xhtml", startPath: `span#kobo\.2\.1`},
		{id: "none", file: "OEBPS/ch2.xhtml", startPath: `span#kobo\.1\.1`},
		{id: "section", file: "OEBPS/ch2.xhtml", chapter: "OEBPS/ch2.xhtml#sec", startPath: `span#kobo\.2\.1`},
		{id: "own", file: "OEBPS/ch2.xhtml", chapter: "The Kobo's title", startPath: `span#kobo\.1\.1`},
	}
	for i := range anns {
		anns[i].typ, anns[i].text, anns[i].mod = "highlight", "Line", mod1
	}
	want := map[string]string{
		"front":   "", // before the first entry: no file name, no guess
		"first":   "One: Loyalties",
		"split":   "One: Loyalties", // goes on in the chapter's second file
		"none":    "Two: The Storm",
		"section": "After the Storm",
		"own":     "The Kobo's title",
	}
	check := func(t *testing.T) {
		t.Helper()
		for id, w := range want {
			if got := title(id); got != w {
				t.Errorf("%s: %q, want %q", id, got, w)
			}
		}
	}

	addBook(2)
	if _, err := e.s.FromKobo(ctx, 1, 2, raws(anns...)); err != nil {
		t.Fatal(err)
	}
	t.Run("as they come in", check)

	// Stored by an older version, located already: put right once, with an event.
	if _, err := e.st.W.Exec(`UPDATE annotations SET chapter_title = chapter_file WHERE kobo_id != 'own'`); err != nil {
		t.Fatal(err)
	}
	if err := e.s.markLocated(ctx, e.st.W, 2, "sha-c|0"); err != nil {
		t.Fatal(err)
	}
	before := len(e.changes())
	if n, err := e.s.relocateStale(ctx); err != nil || n != 1 {
		t.Fatalf("relocateStale = %d, %v", n, err)
	}
	t.Run("stored before", check)
	if len(e.changes()) != before+1 {
		t.Errorf("%d change events, want 1", len(e.changes())-before)
	}
	if n, err := e.s.relocateStale(ctx); err != nil || n != 0 {
		t.Fatalf("second relocateStale = %d, %v", n, err)
	}

	// A book without a file: the file name goes, the place stays.
	if _, err := e.s.FromKobo(ctx, 1, 1, raws(kann{id: "nofile", typ: "highlight", text: "Line", mod: mod1, file: "a.html"})); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.W.Exec(`UPDATE annotations SET chapter_title = 'a.html', position = 0.25, page_label = '7', page_source = 'print' WHERE kobo_id = 'nofile'`); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Relocate(ctx, 1); err != nil {
		t.Fatal(err)
	}
	var pos float64
	var label string
	if err := e.st.R.QueryRow(`SELECT position, page_label FROM annotations WHERE kobo_id = 'nofile'`).Scan(&pos, &label); err != nil {
		t.Fatal(err)
	}
	if title("nofile") != "" || pos != 0.25 || label != "7" {
		t.Errorf("no file: title %q position %v page %q", title("nofile"), pos, label)
	}
}

func TestIsFileName(t *testing.T) {
	for _, c := range []struct {
		title, file string
		want        bool
	}{
		{"OEBPS/xhtml/045-chapter38.html", "OEBPS/xhtml/045-chapter38.html", true},
		{"045-chapter38.html", "OEBPS/xhtml/045-chapter38.html", true},
		{"text/part0016.HTM#x", "", true},
		{"chapter-1", "text/chapter-1", true}, // a file without an extension
		{"38 Paragon's Captain", "OEBPS/xhtml/045-chapter38.html", false},
		{"Learning HTML", "a.xhtml", false},
		{"Prologue", "Prologue.xhtml", false},
	} {
		if got := isFileName(c.title, c.file); got != c.want {
			t.Errorf("isFileName(%q, %q) = %v", c.title, c.file, got)
		}
	}
}
