package highlights

// Kobo highlight safety (pass-2 review P2-B: BS-24 to BS-27).

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A quote sent before the library book was linked to another Hardcover book is taken off the old book and added to the new one; a plain text change is updated in place (BS-24).
func TestQuoteFollowsRelink(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	fq := &fakeQuotes{ready: true}
	e.s.Quotes = fq
	e.s.FromKobo(ctx, 1, 1, raws(kann{id: "q1", typ: "highlight", text: "Line", mod: mod1}))
	if _, err := e.s.SetSettings(ctx, Settings{HardcoverQuotes: "all", HardcoverPrivacy: "private"}); err != nil {
		t.Fatal(err)
	}
	e.s.pushQuotes(ctx)
	if s, _ := fq.take(); len(s) != 1 || s[0].hcBook != 501 {
		t.Fatalf("first send %+v", s)
	}
	sentBook := func() int64 {
		var b int64
		e.st.R.QueryRow(`SELECT COALESCE(hc_book_id, 0) FROM annotations WHERE kobo_id = 'q1'`).Scan(&b)
		return b
	}
	if sentBook() != 501 {
		t.Fatalf("Hardcover book of the quote not kept: %d", sentBook())
	}

	// Same book, new text: updated in place.
	e.s.FromKobo(ctx, 1, 1, raws(kann{id: "q1", typ: "highlight", text: "Line, longer", mod: mod2}))
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(d) != 0 || len(s) != 1 || s[0].journal != 1001 || s[0].hcBook != 501 {
		t.Fatalf("text change: saved %+v deleted %v, want an update of 1001", s, d)
	}

	// Linked to another Hardcover book: off the old one, onto the new one.
	e.st.W.Exec(`UPDATE books SET hardcover_id = 777 WHERE id = 1`)
	e.s.pushQuotes(ctx)
	s, d := fq.take()
	if len(d) != 1 || d[0] != 1001 || len(s) != 1 || s[0].journal != 0 || s[0].hcBook != 777 {
		t.Fatalf("relink: saved %+v deleted %v, want 1001 deleted and a new quote on 777", s, d)
	}
	if r := e.mustRow(t, "q1"); r.Journal.Int64 != 1002 || sentBook() != 777 {
		t.Errorf("after relink: journal %d, book %d", r.Journal.Int64, sentBook())
	}
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(s)+len(d) != 0 {
		t.Errorf("sent again: %+v %v", s, d)
	}
}

// A quote sent before the Hardcover book was kept, and out of date now, is added afresh; the old one is removed first. If removing fails, nothing else happens and it is tried again.
func TestQuoteOfUnknownBook(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	fq := &fakeQuotes{ready: true}
	e.s.Quotes = fq
	e.s.FromKobo(ctx, 1, 1, raws(kann{id: "q1", typ: "highlight", text: "Line", mod: mod1}))
	e.s.SetSettings(ctx, Settings{HardcoverQuotes: "all", HardcoverPrivacy: "private"})
	e.s.pushQuotes(ctx)
	fq.take()
	// As sent by an older version: no book, and linked elsewhere since.
	e.st.W.Exec(`UPDATE annotations SET hc_book_id = NULL WHERE kobo_id = 'q1'`)
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(s)+len(d) != 0 {
		t.Fatalf("up to date quote of unknown book touched: %+v %v", s, d)
	}
	e.st.W.Exec(`UPDATE books SET hardcover_id = 777 WHERE id = 1`)
	fq.failDelete = true
	e.s.pushQuotes(ctx)
	if s, _ := fq.take(); len(s) != 0 {
		t.Fatalf("added although the old quote could not be removed: %+v", s)
	}
	if r := e.mustRow(t, "q1"); r.Journal.Int64 != 1001 {
		t.Fatalf("journal lost after failed removal: %d", r.Journal.Int64)
	}
	fq.failDelete = false
	e.s.pushQuotes(ctx)
	if s, d := fq.take(); len(d) != 1 || d[0] != 1001 || len(s) != 1 || s[0].hcBook != 777 || s[0].journal != 0 {
		t.Fatalf("saved %+v deleted %v", s, d)
	}
}

// A highlight deleted here stays out of the purge while its quote is still on Hardcover, and is purged once the quote is gone (BS-25). One purged by an older version still has its quote removed.
func TestTrashKeepsUnsentRemoval(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	fq := &fakeQuotes{ready: true}
	e.s.Quotes = fq
	e.s.FromKobo(ctx, 1, 1, raws(kann{id: "q1", typ: "highlight", text: "One", mod: mod1}, kann{id: "q2", typ: "highlight", text: "Two", mod: mod1}))
	e.s.SetSettings(ctx, Settings{HardcoverQuotes: "all", HardcoverPrivacy: "private"})
	e.s.pushQuotes(ctx)
	fq.take()
	old := time.Now().UTC().AddDate(0, 0, -(TrashDays + 1))
	e.st.W.Exec(`UPDATE annotations SET deleted_at = ?, deleted_by = 'user'`, old)

	fq.failDelete = true
	e.s.pushQuotes(ctx)
	if err := e.s.cleanTrash(ctx); err != nil {
		t.Fatal(err)
	}
	if r := e.mustRow(t, "q1"); r.Purged || !r.Journal.Valid {
		t.Fatalf("purged with its quote still on Hardcover: %+v", r)
	}
	// As an older version left it: purged, quote still there.
	e.st.W.Exec(`UPDATE annotations SET purged = 1 WHERE kobo_id = 'q2'`)

	fq.failDelete = false
	e.s.pushQuotes(ctx)
	_, d := fq.take()
	if len(d) != 2 {
		t.Fatalf("removed %v, want both quotes", d)
	}
	if err := e.s.cleanTrash(ctx); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"q1", "q2"} {
		if r := e.mustRow(t, k); !r.Purged || r.Journal.Valid {
			t.Errorf("%s: purged %v journal %v", k, r.Purged, r.Journal)
		}
	}
	// A purged highlight cannot be sent by hand.
	if _, err := e.s.SendToHardcover(ctx, e.mustRow(t, "q1").ID); err != ErrNotFound {
		t.Errorf("send of a purged highlight: %v", err)
	}
}

// An undated database import never overwrites a stored copy; an undated new one is kept, and any dated copy later wins over it (BS-26).
func TestUndatedImportKeepsNewer(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	e.s.FromKobo(ctx, 1, 1, raws(kann{id: "bm1", typ: "note", text: "words", note: strp("newer note"), mod: mod2}))
	p := koboDB(t, koboSchema,
		[]any{insBM, "bm1", "u1", "u1!OEBPS!ch1.xhtml", "", "words", "old note", nil, nil, nil, "note", nil, nil},
		[]any{insBM, "bm2", "u1", "u1!OEBPS!ch1.xhtml", "", "fresh", nil, nil, nil, nil, "highlight", nil, nil})
	res, err := e.s.ImportKoboDB(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if res.Imported != 1 || res.Skipped != 1 {
		t.Errorf("result %+v, want bm2 imported and bm1 skipped", res)
	}
	if r := e.mustRow(t, "bm1"); r.Note.String != "newer note" {
		t.Errorf("newer note overwritten: %q", r.Note.String)
	}
	bm2 := e.mustRow(t, "bm2")
	if !bm2.Modified.IsZero() {
		t.Errorf("undated import kept with date %v", bm2.Modified)
	}
	// Importing again changes nothing.
	if again, _ := e.s.ImportKoboDB(ctx, p); again.Imported != 0 {
		t.Errorf("second import %+v", again)
	}
	// A dated copy from the Kobo wins over the undated one.
	e.s.FromKobo(ctx, 1, 1, raws(kann{id: "bm2", typ: "highlight", text: "fresh, edited", mod: mod0}))
	if r := e.mustRow(t, "bm2"); r.Text != "fresh, edited" {
		t.Errorf("dated copy did not win: %q", r.Text)
	}
	// Live Kobo uploads without a date still count as now.
	e.s.FromKobo(ctx, 1, 1, raws(kann{id: "bm1", typ: "note", text: "words", note: strp("from the Kobo")}))
	if r := e.mustRow(t, "bm1"); r.Note.String != "from the Kobo" {
		t.Errorf("undated Kobo upload ignored: %q", r.Note.String)
	}
}

// Pages are worked out again once for books never located, and then only when a book's file or page count changes (BS-27).
func TestRelocateStale(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	chapter := `<html xmlns="http://www.w3.org/1999/xhtml"><body><p>First sentence here. Second and last sentence.</p></body></html>`
	addFile := func(format, name, sha string) {
		t.Helper()
		src := writeZip(t, map[string]string{
			"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
			"OEBPS/content.opf": `<package><manifest><item id="a" href="a.xhtml"/><item id="b" href="b.xhtml"/></manifest>` +
				`<spine><itemref idref="a"/><itemref idref="b"/></spine></package>`,
			"OEBPS/a.xhtml": chapter,
			"OEBPS/b.xhtml": chapter,
		})
		rel := filepath.Join("books", name)
		if err := renameInto(src, filepath.Join(e.s.Paths.Root, rel)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.W.Exec(`INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES (2, ?, ?, 1, ?, ?)`,
			format, rel, sha, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	addFile("epub", "b.epub", "sha-old")
	e.s.FromKobo(ctx, 1, 2, raws(kann{id: "p2", typ: "highlight", text: "Line", mod: mod1, progress: f64p(0.5), file: "OEBPS/b.xhtml"}))
	label := func() string {
		var l string
		e.st.R.QueryRow(`SELECT COALESCE(page_label, '') FROM annotations WHERE kobo_id = 'p2'`).Scan(&l)
		return l
	}
	if label() != "" {
		t.Fatalf("label %q without a page count", label())
	}
	run := func(want int) {
		t.Helper()
		n, err := e.s.relocateStale(ctx)
		if err != nil || n != want {
			t.Fatalf("relocateStale = %d, %v; want %d", n, err, want)
		}
	}
	run(1) // never located
	run(0)
	before := len(e.changes())
	e.st.W.Exec(`UPDATE books SET page_count = 300 WHERE id = 2`)
	run(1)
	if label() == "" {
		t.Fatal("no page estimate after the page count was set")
	}
	if len(e.changes()) == before {
		t.Error("no change event for the new page numbers")
	}
	run(0)
	// A new book file: located again; nothing changed, so no event.
	before = len(e.changes())
	addFile("kepub", "b.kepub.epub", "sha-new")
	run(1)
	run(0)
	if len(e.changes()) != before {
		t.Errorf("change event although no page moved: %v", e.changes()[before:])
	}
	// A file that cannot be read keeps the pages known, and is tried again
	// once it can be.
	old := label()
	e.st.W.Exec(`UPDATE book_files SET path = 'books/missing.kepub.epub', sha256 = 'sha-3' WHERE book_id = 2 AND format = 'kepub'`)
	e.st.W.Exec(`UPDATE books SET page_count = 100 WHERE id = 2`)
	run(0)
	if label() != old {
		t.Errorf("label %q after an unreadable file, want %q kept", label(), old)
	}
	e.st.W.Exec(`UPDATE book_files SET path = 'books/b.kepub.epub' WHERE book_id = 2 AND format = 'kepub'`)
	run(1)
	if label() == old || label() == "" {
		t.Errorf("label %q not worked out again for 100 pages", label())
	}
	run(0)
}
