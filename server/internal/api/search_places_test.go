package api

// A search hit through the whole server: the place the search names opens in
// the book's KEPUB at exactly those words, also when a chapter has several
// equal hits.

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"unicode/utf16"

	"bookserver/internal/epub/epubtest"
)

// lanternEPUB has three hits of "lantern" in chapter one, each in its own
// sentence and too far apart to share a passage, and one in chapter two.
func lanternEPUB(title string) []byte {
	far := "<p>" + strings.Repeat("Rain fell on the quiet town all night. ", 8) + "</p>"
	page := func(body string) string {
		return `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>p</title></head><body>` + body + `</body></html>`
	}
	return epubtest.Package(`<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="uid">
 <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
  <dc:identifier id="uid">urn:uuid:5b7d1c02-93a4-4c1e-a7de-2f6b4e9d0a11</dc:identifier>
  <dc:title>`+title+`</dc:title><dc:creator>Lena Light</dc:creator><dc:language>en</dc:language>
 </metadata>
 <manifest>
  <item id="one" href="one.xhtml" media-type="application/xhtml+xml"/>
  <item id="two" href="two.xhtml" media-type="application/xhtml+xml"/>
 </manifest>
 <spine><itemref idref="one"/><itemref idref="two"/></spine>
</package>`, map[string]string{
		"OEBPS/one.xhtml": page(`<h1>Harbour</h1><p>A first lantern hung by the door.</p>` + far +
			`<p>The <i>second lan</i>tern swung 🌊 in the wind.</p>` + far + `<p>He lit the third Lantern, then left.</p>`),
		"OEBPS/two.xhtml": page(`<h1>Road</h1><p>One last lantern showed the road.</p>`),
	})
}

func TestSearchHitOpensAtItsWords(t *testing.T) {
	env := newAPIEnv(t)
	c := newContract(t, env)
	if imp := env.uploadBooks(map[string][]byte{"Lanterns.epub": lanternEPUB("Lanterns")}); imp.Status != Done {
		t.Fatalf("import: %+v", imp)
	}
	var found BookPage
	env.must(200, "GET", "/api/books?q=Lanterns", nil, &found)
	if len(found.Items) != 1 {
		t.Fatalf("the upload: %+v", found)
	}
	id := found.Items[0].Id
	c.mark()
	c.waitIndexed(id)
	_, kepubData := env.do("GET", fmt.Sprintf("/api/books/%d/files/kepub", id), nil)
	files := unzip(t, kepubData)

	// opened follows a snippet as the reader does: the marked words, and the
	// whole sentence they start in.
	opened := func(s TextSnippet, q string) (words, sentence string) {
		t.Helper()
		if s.File == nil || s.Match == nil {
			t.Fatalf("%q: a passage without a place: %+v", q, s)
		}
		r := decode[ReaderRange](t, c.call(200, "GET", fmt.Sprintf("/reader/%d/find?q=%s&file=%s&match=%d",
			id, url.QueryEscape(q), url.QueryEscape(*s.File), *s.Match), nil))
		spans := sentenceText(t, files[*s.File])
		from := spans[r.Start.Span]
		sentence = string(utf16.Decode(from))
		if r.Start.Span == r.End.Span {
			return string(utf16.Decode(from[r.Start.Char:r.End.Char])), sentence
		}
		return string(utf16.Decode(from[r.Start.Char:])) + string(utf16.Decode(spans[r.End.Span][:r.End.Char])), sentence
	}
	inBook := func(q string) []TextSnippet {
		t.Helper()
		out := decode[BookTextSearchResult](t, c.call(200, "GET", fmt.Sprintf("/books/%d/text-search?q=%s", id, url.QueryEscape(q)), nil))
		return out.Items
	}

	for _, want := range []struct {
		q, words string
		// What the sentence each passage must open in holds, in reading order.
		// The italics end inside "lantern", so that word starts in "second lan".
		in []string
	}{
		{"lantern", "lantern", []string{"A first lantern", "second lan", "third Lantern", "One last lantern"}},
		{`"second lantern swung"`, "second lantern swung", []string{"second lan"}},
		{"second lantern", "second lantern", []string{"second lan"}},
		{"last lantern", "last lantern", []string{"One last lantern"}},
	} {
		got := inBook(want.q)
		if len(got) != len(want.in) {
			t.Fatalf("%q: %d passages, want %d", want.q, len(got), len(want.in))
		}
		for i, s := range got {
			words, sentence := opened(s, want.q)
			// "Lantern" in the third is the book's own capital.
			if !strings.EqualFold(words, want.words) || !strings.Contains(sentence, want.in[i]) {
				t.Errorf("%q passage %d opens %q in %q, want %q in the sentence with %q", want.q, i, words, sentence, want.words, want.in[i])
			}
		}
	}

	// The global search names places the same way.
	res := decode[TextSearchResult](t, c.call(200, "GET", "/search/text?q=third+lantern", nil))
	if len(res.Items) != 1 || len(res.Items[0].Snippets) != 1 {
		t.Fatalf("global search: %+v", res.Items)
	}
	if words, sentence := opened(res.Items[0].Snippets[0], res.Query); words != "third Lantern" || !strings.Contains(sentence, "He lit the third") {
		t.Errorf("global hit opens %q in %q", words, sentence)
	}
	// The place named is shown in the passage itself.
	var hit []string
	for _, p := range res.Items[0].Snippets[0].Parts {
		if p.Hit != nil && *p.Hit {
			hit = append(hit, p.Text)
		}
	}
	if strings.Join(hit, "|") != "third Lantern," && strings.Join(hit, "|") != "third Lantern" {
		t.Errorf("the passage marks %q", hit)
	}
}
