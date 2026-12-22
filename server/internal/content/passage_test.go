package content_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf16"

	"bookserver/internal/content"
	"bookserver/internal/epub"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/kepub"
	"bookserver/internal/readertype"
	"bookserver/internal/search"
)

func span(id, text string) string {
	return `<span class="koboSpan" id="` + id + `">` + text + `</span>`
}

func kpage(body string) []byte {
	return []byte(`<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>lighthouse</title></head><body>` + body + `</body></html>`)
}

func spot(s string, c int) readertype.Spot { return readertype.Spot{Span: s, Char: c} }

func TestFindPassage(t *testing.T) {
	page := kpage(`<p>` + span("kobo.1.1", "The keeper climbed. ") + span("kobo.1.2", "The lighthouse stood dark. ") + `</p>` +
		`<p>` + span("kobo.2.1", "Über 😀 the lighthouse, the LIGHTHOUSE!") + `</p>` +
		`<pre>secret lighthouse code</pre>` +
		`<p>` + span("kobo.3.1", "Gone.") + `</p>`)

	for _, c := range []struct {
		name, q    string
		n          int
		start, end readertype.Spot
	}{
		// The title says lighthouse too: the head is not part of the page.
		{"first", "lighthouse", 0, spot("kobo.1.2", 4), spot("kobo.1.2", 14)},
		// After "Über " (5) and the emoji (two units) and " the " (5).
		{"second", "lighthouse", 1, spot("kobo.2.1", 12), spot("kobo.2.1", 22)},
		{"third", "lighthouse", 2, spot("kobo.2.1", 28), spot("kobo.2.1", 38)},
		// Outside every sentence: from the end of the one before to the start
		// of the one after.
		{"in a preformatted block", "lighthouse", 3, spot("kobo.2.1", 39), spot("kobo.3.1", 0)},
		{"there is no fifth: the first", "lighthouse", 4, spot("kobo.1.2", 4), spot("kobo.1.2", 14)},
		{"negative: the first", "lighthouse", -1, spot("kobo.1.2", 4), spot("kobo.1.2", 14)},
		{"a phrase over two sentences", `"climbed the lighthouse"`, 0, spot("kobo.1.1", 11), spot("kobo.1.2", 14)},
		{"over a paragraph end", `"stood dark über"`, 0, spot("kobo.1.2", 15), spot("kobo.2.1", 4)},
		{"accents and case do not matter", "uber", 0, spot("kobo.2.1", 0), spot("kobo.2.1", 4)},
		{"a word being typed", "keep", 0, spot("kobo.1.1", 4), spot("kobo.1.1", 10)},
		// Words typed without quotes that stand together are marked together,
		// whichever of them the match number names.
		{"two words side by side", "keeper climbed ", 0, spot("kobo.1.1", 4), spot("kobo.1.1", 18)},
		{"named by the second of them", "keeper climbed ", 1, spot("kobo.1.1", 4), spot("kobo.1.1", 18)},
		{"typed the other way round", "climbed keeper ", 0, spot("kobo.1.1", 4), spot("kobo.1.1", 18)},
		{"a phrase and the word after it", `"the keeper" climbed `, 0, spot("kobo.1.1", 0), spot("kobo.1.1", 18)},
		// "the lighthouse, the LIGHTHOUSE": two pairs, kept apart by the comma.
		{"a comma ends the run", "lighthouse the ", 3, spot("kobo.2.1", 8), spot("kobo.2.1", 22)},
		{"and the run after it", "lighthouse the ", 6, spot("kobo.2.1", 24), spot("kobo.2.1", 38)},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := content.FindPassage(page, content.ParseQuery(c.q), c.n)
			want := readertype.Range{Start: c.start, End: c.end}
			if !ok || got != want {
				t.Errorf("%q #%d = %+v, %v; want %+v", c.q, c.n, got, ok, want)
			}
		})
	}

	for name, c := range map[string]struct {
		page []byte
		q    string
	}{
		"no match":              {page, "windmill"},
		"an empty query":        {page, "  "},
		"only in the head":      {kpage("<p>" + span("kobo.1.1", "x") + "</p>"), "lighthouse"},
		"a page without spans":  {kpage("<p>The lighthouse.</p>"), "lighthouse"},
		"a whole word wanted":   {page, "keep "},
		"a phrase out of order": {page, `"lighthouse climbed"`},
	} {
		if got, ok := content.FindPassage(c.page, content.ParseQuery(c.q), 0); ok {
			t.Errorf("%s: found %+v", name, got)
		}
	}
}

// ---- checked against a browser-like reading of real conversions ----

// spans reads a KEPUB page with an XML parser, as a browser does: every
// sentence span's id and text, in document order.
func spans(t *testing.T, data []byte) (ids []string, text map[string][]uint16) {
	t.Helper()
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	text = map[string][]uint16{}
	var open []string
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return ids, text
		}
		if err != nil {
			t.Fatalf("page is not XML: %v", err)
		}
		switch v := tok.(type) {
		case xml.StartElement:
			id := ""
			for _, a := range v.Attr {
				if a.Name.Local == "id" && strings.HasPrefix(a.Value, "kobo.") {
					id = a.Value
					ids = append(ids, id)
				}
			}
			open = append(open, id)
		case xml.EndElement:
			open = open[:len(open)-1]
		case xml.CharData:
			for _, id := range open {
				if id != "" {
					text[id] = append(text[id], utf16.Encode([]rune(string(v)))...)
				}
			}
		}
	}
}

// selected is the text a reader would mark for a passage.
func selected(t *testing.T, data []byte, p readertype.Range) string {
	t.Helper()
	ids, text := spans(t, data)
	var out []uint16
	in := false
	for _, id := range ids {
		s := text[id]
		from, to := 0, len(s)
		if id == p.Start.Span {
			in, from = true, p.Start.Char
		}
		if id == p.End.Span {
			to = p.End.Char
		}
		if in {
			if from > to || to > len(s) {
				t.Fatalf("passage %+v does not fit span %s (%d units)", p, id, len(s))
			}
			out = append(out, s[from:to]...)
		}
		if id == p.End.Span {
			if !in {
				t.Fatalf("passage %+v ends before it starts", p)
			}
			return string(utf16.Decode(out))
		}
	}
	t.Fatalf("passage %+v: spans not in the page", p)
	return ""
}

// letters is a text without what may differ between two ways of cutting it,
// or what a search does not tell apart (case, accents).
func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, search.Normalize(s))
}

// kepubOf converts an EPUB file and opens both.
func kepubOf(t *testing.T, src string) (plain, kobo *epub.Book) {
	t.Helper()
	dir := t.TempDir()
	dst := filepath.Join(dir, "b.kepub.epub")
	if _, err := kepub.Convert(context.Background(), src, dst, dir, kepub.Metadata{Title: "T"}); err != nil {
		t.Fatal(err)
	}
	open := func(p string) *epub.Book {
		b, err := epub.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { b.Close() })
		return b
	}
	return open(src), open(dst)
}

func page(t *testing.T, b *epub.Book, name string) []byte {
	t.Helper()
	e, ok := b.Entry(name)
	if !ok {
		t.Fatalf("no %s", name)
	}
	rc, err := e.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The search counts matches in the EPUB's text; the reader finds the n-th in
// the KEPUB. Both must mean the same words.
func TestFindPassageInAConvertedBook(t *testing.T) {
	chapter := `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>c</title></head><body>
<h1>The Lantern</h1>
<p>A lantern hung there. The <i>lan</i>tern swung &amp; creaked! “Lantern,” she said.</p>
<p>No light&#160;at all. <span>Then the <b>lantern</b> 🕯 returned.</span></p>
<pre>lantern lantern</pre><p>The end.</p></body></html>`
	src := filepath.Join(t.TempDir(), "b.epub")
	os.WriteFile(src, epubtest.Package(`<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="u">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier id="u">x</dc:identifier><dc:title>T</dc:title></metadata>
<manifest><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c"/></spine></package>`,
		map[string]string{"OEBPS/c.xhtml": chapter}), 0o644)
	_, kobo := kepubOf(t, src)
	data := page(t, kobo, "OEBPS/c.xhtml")

	q := content.ParseQuery("lantern ")
	// Heading, three in the first paragraph, one in the second.
	for n, want := range []string{"Lantern", "lantern", "lantern", "Lantern", "lantern"} {
		p, ok := content.FindPassage(data, q, n)
		if !ok {
			t.Fatalf("match %d not found", n)
		}
		if got := selected(t, data, p); got != want {
			t.Errorf("match %d marks %q, want %q", n, got, want)
		}
	}
	p, ok := content.FindPassage(data, content.ParseQuery(`"all then the lantern returned"`), 0)
	if !ok {
		t.Fatal("phrase not found")
	}
	if got, want := letters(selected(t, data, p)), "allthenthelanternreturned"; got != want {
		t.Errorf("phrase marks %q, want %q", got, want)
	}
}

// TestFindPassageInSampleBooks does the same on real books when
// BOOKSERVER_SAMPLE_EPUBS names a folder of them: every chapter of the
// conversion reads the same with and without places, and words picked from
// the EPUB are found, in the same number, at the right spot in the KEPUB.
func TestFindPassageInSampleBooks(t *testing.T) {
	dir := os.Getenv("BOOKSERVER_SAMPLE_EPUBS")
	if dir == "" {
		t.Skip("BOOKSERVER_SAMPLE_EPUBS not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.epub"))
	if len(files) == 0 {
		t.Fatalf("no books in %s", dir)
	}
	books, checked, wrong := 0, 0, 0
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			plain, kobo := kepubOf(t, f)
			books++
			for _, c := range kobo.Chapters() {
				data := page(t, kobo, c.File)
				_, text := epub.HTMLText(data)
				if with, _ := epub.SpanText(data); with != text {
					t.Errorf("%s: two texts", c.File)
				}
				if _, ok := plain.Entry(c.File); !ok || !bytes.Contains(data, []byte(`id="kobo.`)) {
					continue // a page the conversion added, or one without text
				}
				_, before := epub.HTMLText(page(t, plain, c.File))
				words := strings.FieldsFunc(before, func(r rune) bool { return !unicode.IsLetter(r) })
				if len(words) < 8 {
					continue
				}
				// Two words from three places of the chapter, as a phrase.
				for _, at := range []int{0, len(words) / 2, len(words) - 2} {
					phrase := words[at] + " " + words[at+1]
					q := content.ParseQuery(fmt.Sprintf("%q", phrase))
					for _, n := range []int{0, 1} {
						p, ok := content.FindPassage(data, q, n)
						if !ok {
							continue // the two were not one phrase (digits or a break between them)
						}
						checked++
						if got := letters(selected(t, data, p)); !strings.Contains(got, letters(phrase)) {
							wrong++
							if wrong < 20 {
								t.Errorf("%s: %q #%d marks %q", c.File, phrase, n, got)
							}
						}
					}
				}
			}
		})
	}
	t.Logf("%d books, %d passages checked, %d wrong", books, checked, wrong)
	if checked == 0 {
		t.Error("nothing was checked")
	}
}
