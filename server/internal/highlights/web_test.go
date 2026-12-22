package highlights

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"bookserver/internal/epub/epubtest"
	"bookserver/internal/readertype"
)

const (
	ch1 = "OEBPS/ch1.xhtml"
	ch2 = "OEBPS/ch2.xhtml"
	// A web highlight's id, as the reader makes them.
	webID = "0f8fad5b-d9cb-469f-a165-70867728950e"
)

// readerSetup is hlSetup with a KEPUB for book 1 (100 pages): chapter one
// with umlauts, an emoji and an entity, chapter two with a sentence start
// that comes twice. The clock stands at 2026-12-22 18:04:11.5 UTC.
func readerSetup(t *testing.T) *hlEnv {
	t.Helper()
	e := hlSetup(t)
	e.s.Now = func() time.Time { return time.Date(2026, 12, 22, 18, 4, 11, 5e8, time.UTC) }
	e.s.Loc = time.UTC
	// <title/> is empty in XHTML: what follows it is not the title's text.
	page := func(body string) string {
		return `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml">` +
			`<head><title/><style>span{}</style></head><body>` + body + `</body></html>`
	}
	span := func(id, text string) string { return `<span class="koboSpan" id="` + id + `">` + text + `</span>` }
	book := epubtest.Package(`<package xmlns="http://www.idpf.org/2007/opf" version="3.0"><manifest>`+
		`<item id="a" href="ch1.xhtml" media-type="application/xhtml+xml"/>`+
		`<item id="b" href="ch2.xhtml" media-type="application/xhtml+xml"/>`+
		`<item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>`+
		`</manifest><spine><itemref idref="a"/><itemref idref="b"/></spine></package>`,
		map[string]string{
			"OEBPS/nav.xhtml": `<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><body>` +
				`<nav epub:type="toc"><ol><li><a href="ch1.xhtml">The Lamp</a></li><li><a href="ch2.xhtml">Tides</a></li></ol></nav></body></html>`,
			ch1: page("\n<h1>" + span("kobo.1.1", "The Lamp") + "</h1>\n" +
				"<p>" + span("kobo.2.1", "Über den Wäldern stand der Mond. ") + span("kobo.2.2", "A fox 🦊 ran by.") + "</p>\n" +
				"<p>" + span("kobo.3.1", "“Come in,” she said &amp; smiled.") + "</p>\n"),
			ch2: page("<p>" + span("kobo.1.1", "The tide came in. ") + span("kobo.1.2", "The tide went out.") + "</p>"),
		})
	p := filepath.Join(e.s.Paths.Root, "books", "u1", "lamp.kepub.epub")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, book, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.W.Exec(`UPDATE books SET page_count = 100 WHERE id = 1;
		INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES (1, 'kepub', 'books/u1/lamp.kepub.epub', 1, 'sha1', ?)`,
		time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	return e
}

func spot(span string, char int) readertype.Spot { return readertype.Spot{Span: span, Char: char} }

func rng(file, from string, a int, to string, b int) readertype.Range {
	return readertype.Range{File: file, Start: spot(from, a), End: spot(to, b)}
}

// onKobo is a highlight as a Kobo sends it, with its spots.
func onKobo(id, text, mod, file, from string, a int, to string, b int) json.RawMessage {
	data, _ := json.Marshal(map[string]any{
		"id": id, "type": "highlight", "highlightedText": text, "clientLastModifiedUtc": mod,
		"location": map[string]any{"span": map[string]any{
			"chapterFilename": file, "startPath": koboPath(from), "startChar": a, "endPath": koboPath(to), "endChar": b,
		}},
	})
	return data
}

func readerList(t *testing.T, e *hlEnv, bookID int64) map[string]ReaderHighlight {
	t.Helper()
	list, err := e.s.ReaderList(context.Background(), bookID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]ReaderHighlight{}
	for _, h := range list {
		out[h.Text] = h
	}
	return out
}

func create(t *testing.T, e *hlEnv, id, text string, r readertype.Range, note *string) ReaderHighlight {
	t.Helper()
	h, err := e.s.CreateWeb(context.Background(), 1, NewWebHighlight{ID: id, Range: r, Text: text, Note: note})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// state is "kept", "trashed (by whom)" for the highlight with that Kobo id.
func state(t *testing.T, e *hlEnv, koboID string) string {
	t.Helper()
	var by *string
	var deleted *time.Time
	if err := e.st.R.QueryRow(`SELECT deleted_at, deleted_by FROM annotations WHERE kobo_id = ?`, koboID).Scan(&deleted, &by); err != nil {
		t.Fatal(koboID, err)
	}
	if deleted == nil {
		return "kept"
	}
	return "trashed by " + *by
}

// No list from a Kobo or its cloud ever takes a web highlight away, not even
// after a Kobo has sent it back; only a deletion that names it does.
func TestKoboListsKeepWebHighlights(t *testing.T) {
	e := readerSetup(t)
	ctx := context.Background()
	create(t, e, webID, "The Lamp", rng(ch1, "kobo.1.1", 0, "kobo.1.1", 8), nil)
	k1 := onKobo("k1", "Über den Wäldern", mod1, ch1, "kobo.2.1", 0, "kobo.2.1", 16)
	k2 := onKobo("k2", "The tide", mod1, ch2, "kobo.1.1", 0, "kobo.1.1", 8)
	if _, err := e.s.FromKobo(ctx, 1, 1, []json.RawMessage{k1, k2}); err != nil {
		t.Fatal(err)
	}
	replace := func(raws ...json.RawMessage) {
		t.Helper()
		if _, err := e.s.ReplaceFromKobo(ctx, 1, 1, raws); err != nil {
			t.Fatal(err)
		}
	}
	replace(k2)
	if a, b := state(t, e, "k1"), state(t, e, webID); a != "trashed by kobo" || b != "kept" {
		t.Fatalf("a list without them: the Kobo's %s, the web's %s", a, b)
	}
	// The Kobo has it now and sends it back as it was.
	var sent string
	if err := e.st.R.QueryRow(`SELECT kobo_json FROM annotations WHERE kobo_id = ?`, webID).Scan(&sent); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.FromKobo(ctx, 1, 1, []json.RawMessage{json.RawMessage(sent)}); err != nil {
		t.Fatal(err)
	}
	h := e.mustRow(t, webID)
	var source string
	var device int64
	if err := e.st.R.QueryRow(`SELECT source, device_id FROM annotations WHERE id = ?`, h.ID).Scan(&source, &device); err != nil || source != "web" || device != 1 {
		t.Fatalf("sent back: source %q device %d %v", source, device, err)
	}
	replace(k2)
	replace()
	if got := state(t, e, webID); got != "kept" {
		t.Fatalf("after a list without it: %s", got)
	}
	// Deleting it on the Kobo names it.
	if _, err := e.s.DeletedOnKobo(ctx, 1, []string{webID}); err != nil {
		t.Fatal(err)
	}
	if got := state(t, e, webID); got != "trashed by kobo" {
		t.Fatalf("deleted on the Kobo: %s", got)
	}
}

// A Kobo's highlight is shown at its exact letters: offsets count UTF-16
// units, and a highlight may run over sentences and paragraphs.
func TestReaderPlacesKoboHighlights(t *testing.T) {
	e := readerSetup(t)
	ctx := context.Background()
	if _, err := e.s.FromKobo(ctx, 1, 1, []json.RawMessage{
		onKobo("a", "fox 🦊 ran", mod1, ch1, "kobo.2.2", 2, "kobo.2.2", 12),
		onKobo("b", "den Wäldern stand der Mond. A fox", mod1, ch1, "kobo.2.1", 5, "kobo.2.2", 5),
		onKobo("c", "ran by.\n“Come in,”", mod1, ch1, "kobo.2.2", 9, "kobo.3.1", 10),
		onKobo("d", "said & smiled", mod1, ch1, "kobo.3.1", 15, "kobo.3.1", 28),
		// Some Kobos name the file without its folder.
		onKobo("e", "went out", mod1, "ch2.xhtml", "kobo.1.2", 9, "kobo.1.2", 17),
		// Offsets counted in letters (the emoji as one) are found by the words.
		onKobo("f", "ran by", mod1, ch1, "kobo.2.2", 8, "kobo.2.2", 14),
		// The sentence is not there (another file of the book): the words are.
		onKobo("g", "came in", mod1, ch2, "kobo.9.9", 0, "kobo.9.9", 7),
		// The words come twice: the ones nearest to where they were.
		onKobo("h", "The tide", mod1, ch2, "kobo.1.2", 5, "kobo.1.2", 13),
		onKobo("i", "not in this book", mod1, ch1, "kobo.2.1", 0, "kobo.2.1", 16),
	}); err != nil {
		t.Fatal(err)
	}
	got := readerList(t, e, 1)
	for text, want := range map[string]readertype.Range{
		"fox 🦊 ran":                        rng(ch1, "kobo.2.2", 2, "kobo.2.2", 12),
		"den Wäldern stand der Mond. A fox": rng(ch1, "kobo.2.1", 5, "kobo.2.2", 5),
		"ran by.\n“Come in,”":               rng(ch1, "kobo.2.2", 9, "kobo.3.1", 10),
		"said & smiled":                     rng(ch1, "kobo.3.1", 15, "kobo.3.1", 28),
		"went out":                          rng(ch2, "kobo.1.2", 9, "kobo.1.2", 17),
		"ran by":                            rng(ch1, "kobo.2.2", 9, "kobo.2.2", 15),
		"came in":                           rng(ch2, "kobo.1.1", 9, "kobo.1.1", 16),
		"The tide":                          rng(ch2, "kobo.1.2", 0, "kobo.1.2", 8),
	} {
		h := got[text]
		if h.Range == nil || *h.Range != want {
			t.Errorf("%q: %+v, want %+v", text, h.Range, want)
		}
		if h.Source != "kobo" || h.Kind != "highlight" {
			t.Errorf("%q: %s %s", text, h.Source, h.Kind)
		}
	}
	if h, ok := got["not in this book"]; !ok || h.Range != nil {
		t.Errorf("words that are gone are listed without a place: %v %+v", ok, h.Range)
	}
}

// The reader's list is in reading order, without bookmarks and deleted ones,
// and lists the highlights of a book whose file cannot be read.
func TestReaderListWhatIsListed(t *testing.T) {
	e := readerSetup(t)
	ctx := context.Background()
	if _, err := e.s.FromKobo(ctx, 1, 1, []json.RawMessage{
		onKobo("late", "went out", mod1, ch2, "kobo.1.2", 9, "kobo.1.2", 17),
		onKobo("early", "The Lamp", mod1, ch1, "kobo.1.1", 0, "kobo.1.1", 8),
		onKobo("middle", "“Come in,”", mod1, ch1, "kobo.3.1", 0, "kobo.3.1", 10),
		onKobo("gone", "smiled", mod1, ch1, "kobo.3.1", 22, "kobo.3.1", 28),
		kann{id: "mark", typ: "dogear", mod: mod1, startPath: "OEBPS/ch1.xhtml#kobo.1.1"}.raw(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Delete(ctx, e.mustRow(t, "gone").ID); err != nil {
		t.Fatal(err)
	}
	texts := func() (out []string) {
		t.Helper()
		list, err := e.s.ReaderList(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range list {
			out = append(out, h.Text)
		}
		return out
	}
	want := []string{"The Lamp", "“Come in,”", "went out"}
	if got := texts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("list %q", got)
	}
	first := readerList(t, e, 1)["The Lamp"]
	if first.ChapterTitle == nil || *first.ChapterTitle != "The Lamp" || first.Position == nil || *first.Position != 0 {
		t.Fatalf("chapter and place: %+v %+v", first.ChapterTitle, first.Position)
	}
	if err := os.Remove(filepath.Join(e.s.Paths.Root, "books", "u1", "lamp.kepub.epub")); err != nil {
		t.Fatal(err)
	}
	e.s.cache = nil
	if got := texts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("without the file: %q", got)
	}
	if h := readerList(t, e, 1)["The Lamp"]; h.Range != nil {
		t.Fatalf("placed without a file: %+v", h.Range)
	}
	if list, err := e.s.ReaderList(ctx, 2); err != nil || len(list) != 0 {
		t.Fatalf("a book without highlights: %v %v", list, err)
	}
	if _, err := e.s.ReaderList(ctx, 99); !errors.Is(err, readertype.ErrNotFound) {
		t.Fatalf("no such book: %v", err)
	}
}

// A highlight made in the reader is kept in the Kobo's own shape, with its
// chapter, position and page, and no device.
func TestCreateWebHighlight(t *testing.T) {
	e := readerSetup(t)
	want := rng(ch1, "kobo.2.2", 2, "kobo.2.2", 12)
	h := create(t, e, webID, " fox 🦊 ran ", want, nil)
	if h.ID == 0 || h.Kind != "highlight" || h.Source != "web" || h.Text != "fox 🦊 ran" || h.Note != nil {
		t.Fatalf("created: %+v", h)
	}
	if h.Range == nil || *h.Range != want {
		t.Fatalf("range: %+v", h.Range)
	}
	if h.ChapterTitle == nil || *h.ChapterTitle != "The Lamp" {
		t.Fatalf("chapter: %v", h.ChapterTitle)
	}
	if h.Position == nil || *h.Position <= 0.2 || *h.Position >= 0.7 {
		t.Fatalf("position: %v", h.Position)
	}
	if !h.CreatedAt.Equal(time.Date(2026, 12, 22, 18, 4, 11, 0, time.UTC)) {
		t.Fatalf("created at %v", h.CreatedAt)
	}
	var raw, label, source string
	var device *int64
	if err := e.st.R.QueryRow(`SELECT kobo_json, page_label, page_source, device_id FROM annotations WHERE id = ?`, h.ID).
		Scan(&raw, &label, &source, &device); err != nil {
		t.Fatal(err)
	}
	if device != nil || source != "estimate" || label == "" {
		t.Fatalf("device %v, page %q %q", device, label, source)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	sp := got["location"].(map[string]any)["span"].(map[string]any)
	// How far into the chapter, the Kobo's way: a share of its text.
	if p, ok := sp["chapterProgress"].(float64); !ok || p <= 0.3 || p >= 0.7 {
		t.Fatalf("chapter progress %v", sp["chapterProgress"])
	}
	delete(sp, "chapterProgress")
	wantJSON := map[string]any{
		"id": webID, "type": "highlight", "highlightedText": "fox 🦊 ran", "clientLastModifiedUtc": "2026-12-22T18:04:11Z",
		"location": map[string]any{"span": map[string]any{
			"chapterFilename": ch1, "chapterTitle": "The Lamp",
			"startPath": `span#kobo\.2\.2`, "startChar": 2.0, "endPath": `span#kobo\.2\.2`, "endChar": 12.0,
		}},
	}
	if !reflect.DeepEqual(got, wantJSON) {
		t.Fatalf("kobo_json %v", got)
	}
	if c := e.changes(); !reflect.DeepEqual(c, []int64{1}) {
		t.Fatalf("changes %v", c)
	}
}

// Sending a highlight again creates nothing, changes nothing and does not
// bring a deleted one back.
func TestCreateWebHighlightTwice(t *testing.T) {
	e := readerSetup(t)
	ctx := context.Background()
	r := rng(ch2, "kobo.1.1", 0, "kobo.1.1", 8)
	first := create(t, e, webID, "The tide", r, strp(" high water "))
	if first.Kind != "note" || first.Note == nil || *first.Note != "high water" {
		t.Fatalf("with a note: %+v", first)
	}
	again := create(t, e, "0F8FAD5B-D9CB-469F-A165-70867728950E", "The tide", r, strp("another"))
	if again.ID != first.ID || *again.Note != "high water" || len(e.changes()) != 1 {
		t.Fatalf("sent again: %+v, changes %v", again, e.changes())
	}
	if err := e.s.Delete(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	after := create(t, e, webID, "The tide", r, nil)
	if after.ID != first.ID || state(t, e, webID) != "trashed by user" || len(readerList(t, e, 1)) != 0 {
		t.Fatalf("sent after deleting: %+v %s", after, state(t, e, webID))
	}
	var n int
	if err := e.st.R.QueryRow(`SELECT COUNT(*) FROM annotations`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d rows %v", n, err)
	}
	// The same id for another book is a mistake of the client.
	if _, err := e.st.W.Exec(`INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES (2, 'kepub', 'books/u1/lamp.kepub.epub', 1, 'sha1', ?)`,
		time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.CreateWeb(ctx, 2, NewWebHighlight{ID: webID, Range: r, Text: "The tide"}); !errors.Is(err, readertype.ErrInvalid) {
		t.Fatalf("another book: %v", err)
	}
}

// A highlight that arrives after the book's file changed is never turned
// away: it is put where its words are now, else kept without a place.
func TestCreateWebHighlightAfterFileChanged(t *testing.T) {
	e := readerSetup(t)
	moved := create(t, e, webID, "went out", rng(ch2, "kobo.7.1", 3, "kobo.7.1", 11), nil)
	want := rng(ch2, "kobo.1.2", 9, "kobo.1.2", 17)
	if moved.Range == nil || *moved.Range != want {
		t.Fatalf("moved: %+v", moved.Range)
	}
	var raw string
	if err := e.st.R.QueryRow(`SELECT kobo_json FROM annotations WHERE id = ?`, moved.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	stored := storedHighlight{json: raw}
	if file, a, b := stored.spots(); file != ch2 || a != want.Start || b != want.End {
		t.Fatalf("stored spots %s %+v %+v", file, a, b)
	}
	gone := create(t, e, "7c9e6679-7425-40de-944b-e07fc1f90ae7", "words of another edition", rng("OEBPS/old.xhtml", "kobo.1.1", 0, "kobo.1.1", 5), nil)
	if gone.ID == 0 || gone.Range != nil || gone.Text != "words of another edition" {
		t.Fatalf("gone: %+v", gone)
	}
}

// Requests that are no highlight are refused and store nothing.
func TestCreateWebHighlightRefused(t *testing.T) {
	e := readerSetup(t)
	ctx := context.Background()
	ok := rng(ch1, "kobo.1.1", 0, "kobo.1.1", 8)
	for name, c := range map[string]struct {
		book int64
		h    NewWebHighlight
		want error
	}{
		"no words":         {1, NewWebHighlight{ID: webID, Range: ok, Text: "  "}, readertype.ErrInvalid},
		"no id":            {1, NewWebHighlight{Range: ok, Text: "x"}, readertype.ErrInvalid},
		"no file":          {1, NewWebHighlight{ID: webID, Range: rng("", "kobo.1.1", 0, "kobo.1.1", 8), Text: "x"}, readertype.ErrInvalid},
		"not a sentence":   {1, NewWebHighlight{ID: webID, Range: rng(ch1, "p4", 0, "kobo.1.1", 8), Text: "x"}, readertype.ErrInvalid},
		"empty":            {1, NewWebHighlight{ID: webID, Range: rng(ch1, "kobo.1.1", 3, "kobo.1.1", 3), Text: "x"}, readertype.ErrInvalid},
		"backwards":        {1, NewWebHighlight{ID: webID, Range: rng(ch1, "kobo.2.2", 0, "kobo.2.1", 3), Text: "x"}, readertype.ErrInvalid},
		"a negative":       {1, NewWebHighlight{ID: webID, Range: rng(ch1, "kobo.1.1", -1, "kobo.1.1", 8), Text: "x"}, readertype.ErrInvalid},
		"a book, no KEPUB": {2, NewWebHighlight{ID: webID, Range: ok, Text: "x"}, readertype.ErrNotFound},
		"no book":          {99, NewWebHighlight{ID: webID, Range: ok, Text: "x"}, readertype.ErrNotFound},
	} {
		if _, err := e.s.CreateWeb(ctx, c.book, c.h); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Sentence 10 comes after sentence 9, not before it as text would.
	if !validRange(rng(ch1, "kobo.9.1", 0, "kobo.10.1", 1)) || !validRange(rng(ch1, "kobo.2.9", 5, "kobo.2.10", 1)) {
		t.Error("sentences are ordered by their numbers")
	}
	var n int
	if err := e.st.R.QueryRow(`SELECT COUNT(*) FROM annotations`).Scan(&n); err != nil || n != 0 || len(e.changes()) != 0 {
		t.Fatalf("%d rows %v, changes %v", n, err, e.changes())
	}
}

// The note of a web highlight can be changed and removed; a Kobo's cannot.
// An older copy from a Kobo does not undo the change.
func TestSetWebNote(t *testing.T) {
	e := readerSetup(t)
	ctx := context.Background()
	h := create(t, e, webID, "The tide", rng(ch2, "kobo.1.1", 0, "kobo.1.1", 8), nil)
	var before string
	if err := e.st.R.QueryRow(`SELECT kobo_json FROM annotations WHERE id = ?`, h.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	e.s.Now = func() time.Time { return time.Date(2026, 12, 22, 19, 0, 0, 0, time.UTC) }
	stored := func() (kind string, note *string, obj map[string]any) {
		t.Helper()
		var raw string
		if err := e.st.R.QueryRow(`SELECT kind, note, kobo_json FROM annotations WHERE id = ?`, h.ID).Scan(&kind, &note, &raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			t.Fatal(err)
		}
		return kind, note, obj
	}
	got, err := e.s.SetWebNote(ctx, 1, h.ID, strp(" spring tide "))
	if err != nil || got.Kind != "note" || got.Note == nil || *got.Note != "spring tide" || got.Range == nil || *got.Range != *h.Range {
		t.Fatalf("noted: %+v %v", got, err)
	}
	kind, note, obj := stored()
	if kind != "note" || *note != "spring tide" || obj["type"] != "note" || obj["noteText"] != "spring tide" ||
		obj["clientLastModifiedUtc"] != "2026-12-22T19:00:00Z" || obj["highlightedText"] != "The tide" {
		t.Fatalf("stored %s %v %v", kind, note, obj)
	}
	if _, err := e.s.FromKobo(ctx, 1, 1, []json.RawMessage{json.RawMessage(before)}); err != nil {
		t.Fatal(err)
	}
	if _, note, _ := stored(); note == nil || *note != "spring tide" {
		t.Fatalf("an older copy undid the note: %v", note)
	}
	n := len(e.changes())
	if _, err := e.s.SetWebNote(ctx, 1, h.ID, strp("spring tide")); err != nil || len(e.changes()) != n {
		t.Fatalf("the same note: %v, %d changes", err, len(e.changes())-n)
	}
	got, err = e.s.SetWebNote(ctx, 1, h.ID, strp("  "))
	if err != nil || got.Kind != "highlight" || got.Note != nil {
		t.Fatalf("removed: %+v %v", got, err)
	}
	kind, note, obj = stored()
	if _, has := obj["noteText"]; has || kind != "highlight" || note != nil || obj["type"] != "highlight" {
		t.Fatalf("stored %s %v %v", kind, note, obj)
	}

	if _, err := e.s.FromKobo(ctx, 1, 1, []json.RawMessage{onKobo("k", "The Lamp", mod1, ch1, "kobo.1.1", 0, "kobo.1.1", 8)}); err != nil {
		t.Fatal(err)
	}
	k := e.mustRow(t, "k").ID
	if _, err := e.s.SetWebNote(ctx, 1, k, strp("x")); !errors.Is(err, readertype.ErrConflict) {
		t.Fatalf("a Kobo's: %v", err)
	}
	if kh, err := e.s.Get(ctx, k); err != nil || kh.Note != nil {
		t.Fatalf("a Kobo's note changed: %+v %v", kh.Note, err)
	}
	if _, err := e.s.SetWebNote(ctx, 2, h.ID, strp("x")); !errors.Is(err, readertype.ErrNotFound) {
		t.Fatalf("another book's: %v", err)
	}
	if err := e.s.Delete(ctx, h.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.SetWebNote(ctx, 1, h.ID, strp("x")); !errors.Is(err, readertype.ErrNotFound) {
		t.Fatalf("a deleted one: %v", err)
	}
}

// Web highlights become Hardcover quotes by the same setting as the Kobo's:
// none while it is off, with their note when it is on.
func TestWebHighlightQuotes(t *testing.T) {
	e := readerSetup(t)
	ctx := context.Background()
	fq := &fakeQuotes{ready: true}
	e.s.Quotes = fq
	create(t, e, webID, "The tide", rng(ch2, "kobo.1.1", 0, "kobo.1.1", 8), strp("high water"))
	e.s.pushQuotes(ctx)
	if s, _ := fq.take(); len(s) != 0 {
		t.Fatalf("setting off sent %v", s)
	}
	if _, err := e.s.SetSettings(ctx, Settings{HardcoverQuotes: "all", HardcoverPrivacy: "private"}); err != nil {
		t.Fatal(err)
	}
	e.s.pushQuotes(ctx)
	s, _ := fq.take()
	if len(s) != 1 || s[0].hcBook != 501 || s[0].text != "The tide\n\nhigh water" || s[0].privacy != 3 || s[0].page < 1 {
		t.Fatalf("sent %+v", s)
	}
}
