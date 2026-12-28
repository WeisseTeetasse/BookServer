package epub_test

import (
	"reflect"
	"testing"

	"bookserver/internal/epub"
)

func TestSpanText(t *testing.T) {
	// White space, a nested span of the book's own, an entity, an emoji (two
	// UTF-16 units) and text outside every sentence.
	page := []byte(xhtml("<p><span class=\"koboSpan\" id=\"kobo.1.1\">  Über  &amp; 😀 alles. </span>" +
		"<span class=\"koboSpan\" id=\"kobo.1.2\">A <span class=\"x\">b\u00a0c</span> d.</span></p>" +
		"<pre>loose words</pre>" +
		"<p><i><span class=\"koboSpan\" id=\"kobo.2.1\">un</span></i><span class=\"koboSpan\" id=\"kobo.2.2\">done</span></p>"))
	text, runs := epub.SpanText(page)
	if _, plain := epub.HTMLText(page); text != plain {
		t.Fatalf("text differs from HTMLText:\n%q\n%q", text, plain)
	}
	type word struct {
		word, span string
		char       int
	}
	var got []word
	for _, r := range runs {
		got = append(got, word{text[r.Start:r.End], r.Span, r.Char})
	}
	want := []word{
		{"Über", "kobo.1.1", 2},
		{"&", "kobo.1.1", 8},
		{"😀", "kobo.1.1", 10},
		{"alles.", "kobo.1.1", 13}, // the emoji counted twice
		{"A", "kobo.1.2", 0},
		{"b", "kobo.1.2", 2},
		{"c", "kobo.1.2", 4},
		{"d.", "kobo.1.2", 6},
		{"loose", "", 0},
		{"words", "", 0},
		{"un", "kobo.2.1", 0},
		{"done", "kobo.2.2", 0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("runs:\n got %v\nwant %v", got, want)
	}
}

// The walk the search index uses and the one with places are the same: these
// are the text shapes where they could part.
func TestSpanTextMatchesHTMLText(t *testing.T) {
	for _, page := range []string{
		"",
		"<html><head><title>t</title><style>p{}</style></head><body></body></html>",
		"\ufeff<?xml version=\"1.0\"?><html><body><p>\ufeffStart</p></body></html>",
		"<p> a <b> b </b>c<br/>d </p>\n<div>  </div><h1>Head <span>ing</span></h1>",
		"<p>one<span> </span>two<span/>three</p><ul><li>x</li><li>y</li></ul>",
		"<p>broken <span id=\"kobo.1.1\">never closed",
		"<p>trailing space </p>   ",
		"<html><head><title/></head><body><p>after an empty title</p></body></html>",
	} {
		title, plain := epub.HTMLText([]byte(page))
		text, runs := epub.SpanText([]byte(page))
		if text != plain {
			t.Errorf("%q (title %q): %q, HTMLText %q", page, title, text, plain)
		}
		for _, r := range runs {
			if r.Start >= r.End || r.End > len(text) {
				t.Errorf("%q: run %+v outside %q", page, r, text)
			}
		}
	}
}
