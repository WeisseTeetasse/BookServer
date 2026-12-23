package api

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"bookserver/internal/epub/epubtest"
	"bookserver/internal/kobo"
)

// chapterBook is an EPUB of two chapters with n sentences each. Its KEPUB with
// 100 of them has a page of 245 bytes in front (kepubify adds it) and chapters
// of 7744: sentence k of the first is 1.56 + 0.492 * (k - 1) % into the book,
// of the second 50.78 + 0.492 * (k - 1) %.
func chapterBook(title string, n int) []byte {
	page := `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>c</title></head><body>` +
		strings.Repeat("<p>The lamp was lit again.</p>", n) + `</body></html>`
	return epubtest.Zip(map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container" version="1.0"><rootfiles><rootfile full-path="OEBPS/c.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`,
		"OEBPS/c.opf": `<package xmlns="http://www.idpf.org/2007/opf" version="2.0" unique-identifier="id"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>` + title + `</dc:title><dc:identifier id="id">` + title + `</dc:identifier><dc:language>en</dc:language></metadata>
			<manifest><item id="a" href="one.xhtml" media-type="application/xhtml+xml"/><item id="b" href="two.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="a"/><itemref idref="b"/></spine></package>`,
		"OEBPS/one.xhtml": page, "OEBPS/two.xhtml": page})
}

// uploadChapters adds chapterBook to the library and waits for its KEPUB.
func (e *apiEnv) uploadChapters(title string, sentences int) Book {
	e.t.Helper()
	upload(e.t, e.ts.URL, "chapters.epub", chapterBook(title, sentences))
	var id int64
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		err := e.st.R.QueryRow(`SELECT b.id FROM books b JOIN book_files f ON f.book_id = b.id AND f.format = 'kepub' WHERE b.title = ?`, title).Scan(&id)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("no KEPUB of %q: %v", title, err)
		}
	}
	var b Book
	e.must(200, "GET", fmt.Sprintf("/api/books/%d", id), nil, &b)
	return b
}

// readerPlace calls the web reader's place operations.
func (c *contract) readerPlace() {
	c.t.Helper()
	book := c.env.uploadChapters("Two Lamps", 100)
	base := fmt.Sprintf("/reader/%d/place", book.Id)
	now := time.Now().UTC().Truncate(time.Second)
	report := func(at time.Time, file, span string, more map[string]any) map[string]any {
		r := map[string]any{"session": "contract-1", "at": at.Format(time.RFC3339), "file": "OEBPS/" + file + ".xhtml",
			"span": span, "page": 1, "pages": 3, "seconds": 660, "lookup": false, "lookupSeconds": 0, "finished": false}
		for k, v := range more {
			r[k] = v
		}
		return r
	}
	is := func(what string, p *ReaderPlace, file, span string, percent float64, from ReadingSource, at time.Time) {
		c.t.Helper()
		if p == nil || p.File != "OEBPS/"+file+".xhtml" || p.Span != span || p.Percent == nil || *p.Percent != percent || p.From != from || !p.At.Equal(at) {
			c.t.Errorf("%s: %+v, want %s %s at %v %% from %s at %v", what, p, file, span, percent, from, at)
		}
	}

	p := decode[ReaderPlaces](c.t, c.call(200, "GET", base, nil))
	if p.Place != nil || p.OtherPlace != nil || p.LookupMinutes != 10 { // 10: set above
		c.t.Errorf("a book never opened: %+v, want no places and 10 minutes", p)
	}
	at := c.mark()
	p = decode[ReaderPlaces](c.t, c.call(200, "PUT", base, report(now.Add(-time.Hour), "one", "kobo.51.1", nil)))
	is("reported", p.Place, "one", "kobo.51.1", 26, ReadingSourceWeb, now.Add(-time.Hour))
	c.sent(at, "place", `{"bookId":%d}`, book.Id)
	c.sent(at, "library", `{"action":"updated","bookIds":[%d],"reading":true}`, book.Id)
	if b := decode[Book](c.t, c.call(200, "GET", fmt.Sprintf("/books/%d", book.Id), nil)); b.Status != "reading" || b.Progress == nil || *b.Progress != 0.26 {
		c.t.Errorf("after eleven minutes: %v at %v, want reading at 0.26", b.Status, b.Progress)
	}
	p = decode[ReaderPlaces](c.t, c.call(200, "PUT", base, report(now.Add(-50*time.Minute), "one", "", map[string]any{"page": 2, "pages": 4})))
	if p.Place == nil || p.Place.Span != "" || p.Place.Share == nil || *p.Place.Share != 0.25 || *p.Place.Percent != 13 {
		c.t.Errorf("a page without sentences: %+v, want a quarter of the chapter, 13 %%", p.Place)
	}

	c.call(400, "PUT", base, "{")
	for field, bad := range map[string]any{"session": "short", "file": "", "span": "chapter-1", "page": 4, "pages": 0, "seconds": -1, "lookupSeconds": -1} {
		r := report(now, "one", "kobo.1.1", map[string]any{field: bad})
		if field == "file" {
			r["file"] = ""
		}
		c.call(400, "PUT", base, r)
	}
	for _, missing := range []string{"/reader/999999/place"} {
		c.call(404, "GET", missing, nil)
		c.call(404, "PUT", missing, report(now, "one", "kobo.1.1", nil))
		c.call(404, "POST", missing+"/choose", map[string]any{"keep": "place", "otherAt": now})
	}

	// A Kobo that was offline comes with a place further ahead: which one?
	c.call(409, "POST", base+"/choose", map[string]any{"keep": "place", "otherAt": now})
	dev, err := c.env.srv.Kobo.CreateDevice(c.t.Context(), "Offline Kobo")
	if err != nil {
		c.t.Fatal(err)
	}
	then := now.Add(-2 * time.Hour)
	at = c.mark()
	c.env.koboReports(dev, book, then, 75, "OEBPS/two.xhtml", "kobo.51.1")
	c.sent(at, "place", `{"bookId":%d}`, book.Id)
	p = decode[ReaderPlaces](c.t, c.call(200, "GET", base, nil))
	is("the Kobo's place", p.OtherPlace, "two", "kobo.51.1", 75, ReadingSourceKobo, then)
	c.call(400, "POST", base+"/choose", map[string]any{"keep": "neither", "otherAt": then})
	c.call(409, "POST", base+"/choose", map[string]any{"keep": "otherPlace", "otherAt": now})
	p = decode[ReaderPlaces](c.t, c.call(200, "POST", base+"/choose", map[string]any{"keep": "otherPlace", "otherAt": p.OtherPlace.At}))
	if p.Place == nil || p.Place.Span != "kobo.51.1" || p.Place.File != "OEBPS/two.xhtml" || p.OtherPlace != nil {
		c.t.Errorf("after choosing the Kobo's place: %+v", p)
	}
}

// koboReports is a Kobo saying it reads the book at a place.
func (e *apiEnv) koboReports(dev kobo.Device, book Book, at time.Time, percent int, file, span string) {
	e.t.Helper()
	ts := at.UTC().Format(time.RFC3339)
	body := fmt.Sprintf(`{"ReadingStates":[{"EntitlementId":%[1]q,"LastModified":%[2]q,"StatusInfo":{"Status":"Reading","LastModified":%[2]q,"TimesStartedReading":1},
		"CurrentBookmark":{"LastModified":%[2]q,"ProgressPercent":%[3]d,"ContentSourceProgressPercent":50,"Location":{"Value":%[5]q,"Type":"KoboSpan","Source":%[4]q}}}]}`,
		book.Uuid.String(), ts, percent, file, span)
	req, err := http.NewRequest("PUT", e.ts.URL+kobo.Prefix+dev.Token+"/v1/library/"+book.Uuid.String()+"/state", strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	if data, _ := io.ReadAll(res.Body); res.StatusCode != 200 {
		e.t.Fatalf("Kobo report: %d %s", res.StatusCode, data)
	}
}
