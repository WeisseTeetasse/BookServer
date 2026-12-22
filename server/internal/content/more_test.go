package content

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bookserver/internal/epub"
	"bookserver/internal/epub/epubtest"
)

// chapter is one page of a test book: its table-of-contents title and text.
type chapter struct{ title, text string }

// bookEPUB makes an EPUB whose reading order is the chapters given, with
// an EPUB 3 table of contents.
func bookEPUB(title string, chs ...chapter) []byte {
	var manifest, spine, nav strings.Builder
	files := map[string]string{}
	for i, c := range chs {
		name := fmt.Sprintf("ch%d.xhtml", i+1)
		fmt.Fprintf(&manifest, `<item id="c%d" href="%s" media-type="application/xhtml+xml"/>`, i, name)
		fmt.Fprintf(&spine, `<itemref idref="c%d"/>`, i)
		fmt.Fprintf(&nav, `<li><a href="%s">%s</a></li>`, name, c.title)
		files["OEBPS/"+name] = `<html xmlns="http://www.w3.org/1999/xhtml"><body><p>` + c.text + `</p></body></html>`
	}
	files["OEBPS/nav.xhtml"] = `<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><body><nav epub:type="toc"><ol>` + nav.String() + `</ol></nav></body></html>`
	opf := `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>` + title + `</dc:title></metadata>
		<manifest><item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>` + manifest.String() + `</manifest>
		<spine>` + spine.String() + `</spine></package>`
	return epubtest.Package(opf, files)
}

func openIndex(t *testing.T) *Index {
	t.Helper()
	ix, err := Open(context.Background(), filepath.Join(t.TempDir(), "content.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	return ix
}

// putText indexes a book made of the given page texts.
func putText(t *testing.T, ix *Index, id int64, texts ...string) {
	t.Helper()
	var pages []epub.Page
	for i, s := range texts {
		pages = append(pages, epub.Page{Index: i, Title: fmt.Sprintf("Chapter %d", i+1), Text: s})
	}
	if err := ix.Put(context.Background(), id, fmt.Sprintf("sha-%d", id), pages, nil); err != nil {
		t.Fatal(err)
	}
}

// ParseQuery: words and "quoted phrases", normalised (case, accents,
// punctuation); only a trailing bare word that is still being typed is a
// prefix; an empty query has no phrases and no expression.
func TestParseQueryShapes(t *testing.T) {
	cases := []struct {
		in      string
		phrases [][]string
		prefix  bool
	}{
		{"", nil, false},
		{"   ", nil, false},
		{`"`, nil, false},
		{`""`, nil, false},
		{"Hello World", [][]string{{"hello"}, {"world"}}, true},
		{"Hello World ", [][]string{{"hello"}, {"world"}}, false},
		{`"Fire and Blood" ice`, [][]string{{"fire", "and", "blood"}, {"ice"}}, true},
		{`ice "Fire and Blood"`, [][]string{{"ice"}, {"fire", "and", "blood"}}, false},
		{`ice "fire and`, [][]string{{"ice"}, {"fire", "and"}}, false},
		{`Émile, ZOLA`, [][]string{{"emile"}, {"zola"}}, true},
		{`a "b c" d "e"`, [][]string{{"a"}, {"b", "c"}, {"d"}, {"e"}}, false},
	}
	for _, c := range cases {
		q := ParseQuery(c.in)
		if !reflect.DeepEqual(q.Phrases, c.phrases) || q.Prefix != c.prefix {
			t.Errorf("ParseQuery(%q) = %v prefix %v, want %v prefix %v", c.in, q.Phrases, q.Prefix, c.phrases, c.prefix)
		}
		if len(c.phrases) == 0 && q.Expr() != "" {
			t.Errorf("ParseQuery(%q).Expr() = %q, want empty", c.in, q.Expr())
		}
	}
}

// No typed text can make the FTS5 query fail: quotes, *, -, ^, +, NEAR,
// AND/OR/NOT, parentheses, braces, column filters and odd characters are
// all searched as plain words.
func TestExprIsAlwaysValid(t *testing.T) {
	ctx := context.Background()
	ix := openIndex(t)
	putText(t, ix, 1, "Fish and chips or nothing, not near the sea. Title: the column test. Email a@b.example now.")
	for _, q := range []string{
		`"`, `""`, `"""`, `*`, `**`, `-`, `^`, `+`, `a*`, `-a`, `^a`, `a + b`, `NEAR(a b)`, `NEAR`, `a NEAR/2 b`,
		`a AND b`, `a OR b`, `NOT a`, `a NOT`, `AND`, `OR`, `(a`, `a)`, `()`, `title:a`, `a:b`, `{a b}:c`, `:`,
		`'`, `a'b`, `\`, `%`, `_`, `;`, `"unclosed`, `x"y"z`, `“curly” ‘quotes’`, `🐉 dragon`, `龍`, "tab\tand\nnewline",
		`a""b`, `" OR "`, `"NEAR(" fish`, `chips*"`, strings.Repeat("word ", 50),
	} {
		if _, err := ix.CountMatches(ctx, q); err != nil {
			t.Errorf("CountMatches(%q): %v", q, err)
		}
		if _, err := ix.Books(ctx, ParseQuery(q)); err != nil {
			t.Errorf("Books(%q): %v", q, err)
		}
		if _, err := ix.BookPages(ctx, 1, ParseQuery(q)); err != nil {
			t.Errorf("BookPages(%q): %v", q, err)
		}
	}
	// FTS operator words are found as the words they are.
	for _, q := range []string{"AND", "or", "NOT ", "near", "title:", `"the sea"`, "a@b", "chips*"} {
		if n, err := ix.CountMatches(ctx, q); err != nil || n != 1 {
			t.Errorf("CountMatches(%q) = %d, %v; want 1", q, n, err)
		}
	}
}

// All words must be on one page; "quoted words" must stand together; the
// last word matches as a prefix while it is typed; case and accents are
// ignored.
func TestMatchingRules(t *testing.T) {
	ctx := context.Background()
	ix := openIndex(t)
	putText(t, ix, 1, "The dragon slept.", "A knight rode out.", "Charlotte Brontë wrote it.")
	cases := []struct {
		q    string
		want int // matching pages
	}{
		{"dragon", 1},
		{"drag", 1},          // prefix while typing
		{"drag ", 0},         // a finished word is a whole word
		{"dragon knight", 0}, // on different pages
		{"knight rode", 1},
		{`"rode knight"`, 0}, // phrase in the wrong order
		{`"knight rode"`, 1},
		{"BRONTE", 1},
		{"brontë wrote", 1},
		{"", 0},
	}
	for _, c := range cases {
		if n, err := ix.CountMatches(ctx, c.q); err != nil || n != c.want {
			t.Errorf("CountMatches(%q) = %d, %v; want %d", c.q, n, err, c.want)
		}
	}
}

// Books: one hit per book, best first (a book about the words beats one
// that mentions them once), with its matching pages, best first; BookPages
// lists one book's matching pages in reading order.
func TestBooksAndBookPages(t *testing.T) {
	ctx := context.Background()
	ix := openIndex(t)
	putText(t, ix, 1, "Gardens and flowers.", "A single dragon fruit.", "More gardens.")
	putText(t, ix, 2, "Dragon lore: every dragon, dragon after dragon.", "The dragon king.", "Nothing here.", "Dragon eggs and dragon fire.")
	putText(t, ix, 3, "Quiet.", "Still quiet.") // so "dragon" is on less than half the pages: ranked
	hits, err := ix.Books(ctx, ParseQuery("dragon"))
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 || hits[0].BookID != 2 || hits[1].BookID != 1 {
		t.Fatalf("books %+v", hits)
	}
	if hits[0].Count != 3 || len(hits[0].Pages) != 3 || hits[1].Count != 1 || len(hits[1].Pages) != 1 || hits[0].Score <= hits[1].Score {
		t.Fatalf("pages/scores %+v", hits)
	}
	// Best page first: the one about dragons.
	if ps := hits[0].Pages; ps[0].Index != 0 || ps[0].Rank >= 0 || ps[0].Rank > ps[1].Rank || ps[1].Rank > ps[2].Rank {
		t.Fatalf("best pages %+v", ps)
	}
	pages, err := ix.BookPages(ctx, 2, ParseQuery("dragon"))
	if err != nil {
		t.Fatal(err)
	}
	var idx []int
	for _, p := range pages {
		idx = append(idx, p.Index)
	}
	if !reflect.DeepEqual(idx, []int{0, 1, 3}) || pages[1].Title != "Chapter 2" {
		t.Fatalf("book pages %+v", pages)
	}
	if hits, err := ix.Books(ctx, ParseQuery("")); err != nil || hits != nil {
		t.Fatalf("empty query: %v %v", hits, err)
	}
	if pages, err := ix.BookPages(ctx, 2, ParseQuery("  ")); err != nil || pages != nil {
		t.Fatalf("empty query pages: %v %v", pages, err)
	}
}

// Put records a book that could not be read as failed (no pages), States
// and Stats report it, Remove takes several books out at once, and a
// replaced book's old pages are gone.
func TestIndexStatesAndStats(t *testing.T) {
	ctx := context.Background()
	ix := openIndex(t)
	putText(t, ix, 1, "alpha words", "beta words")
	putText(t, ix, 2, "gamma words")
	if err := ix.Put(ctx, 3, "sha-3", nil, errors.New("not an EPUB")); err != nil {
		t.Fatal(err)
	}
	states, err := ix.States(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]BookState{1: {"sha-1", Version, ""}, 2: {"sha-2", Version, ""}, 3: {"sha-3", Version, "not an EPUB"}}
	if !reflect.DeepEqual(states, want) {
		t.Fatalf("states %+v", states)
	}
	// PERF-11: only the books asked for (an unknown one is simply absent).
	some, err := ix.States(ctx, 3, 42)
	if err != nil || !reflect.DeepEqual(some, map[int64]BookState{3: want[3]}) {
		t.Fatalf("states of 3 and 42: %+v %v", some, err)
	}
	st, err := ix.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Books != 3 || st.Failed != 1 || st.Pages != 3 || st.Chars != int64(len("alpha words")+len("beta words")+len("gamma words")) || st.SizeBytes <= 0 {
		t.Fatalf("stats %+v", st)
	}
	putText(t, ix, 1, "delta only")
	if n, _ := ix.CountMatches(ctx, "alpha"); n != 0 {
		t.Fatalf("old page still found")
	}
	if err := ix.Remove(ctx, 1, 2, 42); err != nil {
		t.Fatal(err)
	}
	if n, _ := ix.CountMatches(ctx, "words"); n != 0 {
		t.Fatalf("removed books still found")
	}
	if states, _ := ix.States(ctx); len(states) != 1 {
		t.Fatalf("states after remove %+v", states)
	}
	if err := ix.Optimize(ctx); err != nil {
		t.Fatal(err)
	}
}

// The text kept in the index (only for measuring) gives the same results.
func TestStoredIndex(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "stored.db")
	ix, err := Open(ctx, path, true)
	if err != nil {
		t.Fatal(err)
	}
	putText(t, ix, 1, "The dragon slept.")
	if n, err := ix.CountMatches(ctx, "dragon"); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	ix.Close()
	// Re-opening an existing index keeps it.
	again, err := Open(ctx, path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if n, _ := again.CountMatches(ctx, "dragon"); n != 1 {
		t.Fatalf("after reopen: %d", n)
	}
}

// Snippets mark the matching words (a phrase as one part), keep the words
// around them (with "…" where text was cut), take the last word's
// punctuation along and squash white space.
func TestSnippetParts(t *testing.T) {
	text := "First line.\n\n   She said   nothing at all, then left!"
	ss, n := ParseQuery(`"she said" left `).snippetsIn(text, 5, false)
	if n != 2 || len(ss) != 1 {
		t.Fatalf("%d matches, %d snippets", n, len(ss))
	}
	want := []Part{{Text: "First line. "}, {Text: "She said", Hit: true}, {Text: " nothing at all, then "}, {Text: "left", Hit: true}, {Text: "!"}}
	if !reflect.DeepEqual(ss[0].parts, want) {
		t.Fatalf("parts %+v", ss[0].parts)
	}
	// A prefix being typed marks the whole word.
	ss, _ = ParseQuery("noth").snippetsIn(text, 1, false)
	if len(ss) != 1 || !strings.Contains(render(ss[0].parts), "[nothing]") {
		t.Fatalf("prefix: %q", render(ss[0].parts))
	}
	// No match: no snippet.
	if ss, n := ParseQuery("dragon").snippetsIn(text, 3, false); ss != nil || n != 0 {
		t.Fatalf("no match: %v %d", ss, n)
	}
}

// The best passages hold the most of the query's words; max limits them.
func TestSnippetsBestFirst(t *testing.T) {
	filler := strings.Repeat("filler ", 50)
	text := "sea once. " + filler + "the sea and the ship together. " + filler + "ship alone."
	ss, n := ParseQuery("sea ship ").snippetsIn(text, 1, false)
	if n != 4 || len(ss) != 1 || !strings.Contains(render(ss[0].parts), "[sea] and the [ship] together") {
		t.Fatalf("best: %d %+v", n, ss)
	}
	ss, _ = ParseQuery("sea ship ").snippetsIn(text, 3, false)
	if len(ss) != 3 {
		t.Fatalf("three passages: %d", len(ss))
	}
}

// Snippets reads the pages given from the EPUB, at most perPage from each
// and limit in all; pages beyond the book are skipped; a missing file is an
// error.
func TestSnippetsFromEPUB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.epub")
	if err := os.WriteFile(path, bookEPUB("B",
		chapter{"One", "The owl called. Later the owl slept."},
		chapter{"Two", "No birds."},
		chapter{"Three", "An owl again, " + strings.Repeat("far ", 60) + "and the owl once more."}), 0o644); err != nil {
		t.Fatal(err)
	}
	pages := []PageHit{{Index: 2, Title: "Three"}, {Index: 0, Title: "One"}, {Index: 9, Title: "Gone"}}
	ctx := context.Background()
	ss, n, err := Snippets(ctx, path, ParseQuery("owl"), pages, SnippetOpts{Limit: 10, PerPage: 1, Count: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 2 || ss[0].Page != 2 || ss[0].Title != "Three" || ss[1].Page != 0 || n != 4 {
		t.Fatalf("one per page: %d %+v", n, ss)
	}
	ss, n, _ = Snippets(ctx, path, ParseQuery("owl"), pages, SnippetOpts{Limit: 1, PerPage: 5, Count: true})
	if len(ss) != 1 || n != 4 {
		t.Fatalf("limit 1, counting: %d %+v", n, ss)
	}
	// Not counting, reading stops once the snippets are cut: the first page
	// given fills the limit, so only its two matches are counted.
	ss, n, _ = Snippets(ctx, path, ParseQuery("owl"), pages, SnippetOpts{Limit: 1, PerPage: 5})
	if len(ss) != 1 || ss[0].Page != 2 || n != 2 {
		t.Fatalf("limit 1, not counting: %d %+v", n, ss)
	}
	// A cancelled search stops reading.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := Snippets(cctx, path, ParseQuery("owl"), pages, SnippetOpts{Limit: 10, PerPage: 1, Count: true}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	if _, _, err := Snippets(ctx, filepath.Join(t.TempDir(), "missing.epub"), ParseQuery("owl"), pages, SnippetOpts{Limit: 1, PerPage: 1}); err == nil {
		t.Fatal("missing file: no error")
	}
}
