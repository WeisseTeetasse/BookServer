package content

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// booksRef is Books as it was before pass 5: every matching page scored
// and sorted by SQLite, every page kept. The new Books must give the same
// books, order, counts and best pages whenever it ranks.
func booksRef(ctx context.Context, ix *Index, q Query) ([]BookHit, error) {
	rows, err := ix.r.QueryContext(ctx, `SELECT p.book_id, p.idx, bm25(text_fts)
		FROM text_fts JOIN pages p ON p.id = text_fts.rowid
		WHERE text_fts MATCH ? ORDER BY bm25(text_fts)`, q.Expr())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byBook := map[int64]*BookHit{}
	var order []*BookHit
	for rows.Next() {
		var id int64
		var p PageHit
		if err := rows.Scan(&id, &p.Index, &p.Rank); err != nil {
			return nil, err
		}
		b := byBook[id]
		if b == nil {
			b = &BookHit{BookID: id}
			byBook[id] = b
			order = append(order, b)
		}
		if len(b.Pages) < 3 {
			b.Score += -p.Rank
		}
		b.Pages = append(b.Pages, p)
	}
	out := make([]BookHit, len(order))
	for i, b := range order {
		out[i] = *b
		out[i].Count = len(b.Pages)
	}
	slices.SortStableFunc(out, func(a, b BookHit) int { return cmpFloat(b.Score, a.Score) })
	return out, rows.Err()
}

type shape struct {
	ID    int64
	Score float64
	Count int
	Pages []int
}

func shapes(hits []BookHit, pages int) []shape {
	out := make([]shape, len(hits))
	for i, h := range hits {
		out[i] = shape{ID: h.BookID, Score: h.Score, Count: h.Count}
		for _, p := range h.Pages[:min(pages, len(h.Pages))] {
			out[i].Pages = append(out[i].Pages, p.Index)
		}
	}
	return out
}

// randomLibrary indexes n books of random pages over a small vocabulary,
// some words rare, some on most pages.
func randomLibrary(t *testing.T, ix *Index, r *rand.Rand, n int) {
	t.Helper()
	vocab := []string{"sea", "ship", "storm", "harbour", "lantern", "rope", "gull", "anchor", "tide", "map"}
	for b := 1; b <= n; b++ {
		var texts []string
		for p := 0; p < 3+r.Intn(8); p++ {
			var sb strings.Builder
			for w := 0; w < 20+r.Intn(200); w++ {
				// Zipf-like: the first words are far more common.
				sb.WriteString(vocab[min(len(vocab)-1, int(r.ExpFloat64()*2))])
				sb.WriteByte(' ')
				if r.Intn(5) == 0 {
					sb.WriteString("the ")
				}
			}
			texts = append(texts, sb.String())
		}
		putText(t, ix, int64(b), texts...)
	}
}

// Whenever a query matches at most half the pages, Books gives what it
// gave before: same books, order, scores, counts and best pages.
func TestBooksRankedSameAsBefore(t *testing.T) {
	ctx := context.Background()
	ix := openIndex(t)
	randomLibrary(t, ix, rand.New(rand.NewSource(7)), 60)
	all, _ := ix.pageCount(ctx)
	ranked := 0
	for _, q := range []string{"lantern", "map ", "rope gull", `"storm harbour"`, "tide map", "harb", "gull anchor rope", "storm lantern", "ma"} {
		pq := ParseQuery(q)
		n, _ := ix.pagesWith(ctx, pq.Expr())
		if 2*n > all {
			continue
		}
		got, err := ix.Books(ctx, pq)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := booksRef(ctx, ix, pq)
		if len(want) > 0 {
			ranked++
		}
		if g, w := shapes(got, bestPages), shapes(want, bestPages); !reflect.DeepEqual(g, w) {
			t.Errorf("%q:\n got %v\nwant %v", q, g, w)
		}
	}
	if ranked < 5 {
		t.Fatalf("only %d queries were ranked; the test library needs more rare words", ranked)
	}
}

// A query on more than half the pages is not scored: every matching book
// comes, the most matching pages first, with its longest pages as its best;
// the count of pages is right.
func TestBooksCommonWordsNotRanked(t *testing.T) {
	ctx := context.Background()
	ix := openIndex(t)
	putText(t, ix, 1, "the sea", "the ship and the gull and the rope")
	putText(t, ix, 2, "the tide", "the map", "a long page about the storm, the harbour and the lantern", "no article here")
	putText(t, ix, 3, "the end")
	putText(t, ix, 4, "the anchor", "the rope")
	hits, err := ix.Books(ctx, ParseQuery("the "))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := shapes(hits, bestPages), []shape{
		{ID: 2, Count: 3, Pages: []int{2, 0, 1}}, // longest first; equal lengths in reading order
		{ID: 1, Count: 2, Pages: []int{1, 0}},
		{ID: 4, Count: 2, Pages: []int{0, 1}},
		{ID: 3, Count: 1, Pages: []int{0}},
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	for _, h := range hits {
		for _, p := range h.Pages {
			if p.Rank != 0 || p.Title != "" {
				t.Fatalf("page %+v", p)
			}
		}
	}
	// Titles fills them in for the pages to be shown.
	ps := slices.Clone(hits[0].Pages)
	if err := ix.Titles(ctx, ps); err != nil || ps[0].Title != "Chapter 3" || ps[1].Title != "Chapter 1" {
		t.Fatalf("titles %+v %v", ps, err)
	}
	if hits[0].Pages[0].Title != "" {
		t.Fatal("Titles changed the shared list")
	}
	// With rare words in the query it is ranked again (by them).
	if hits, _ := ix.Books(ctx, ParseQuery("the lantern")); len(hits) != 1 || hits[0].Score <= 0 {
		t.Fatalf("rare word: %+v", hits)
	}
}

// Many books keep only their few best pages, not every matching one.
func TestBooksKeepBestPagesOnly(t *testing.T) {
	ctx := context.Background()
	ix := openIndex(t)
	var texts []string
	for i := 0; i < 12; i++ {
		texts = append(texts, strings.Repeat("owl ", i+1)+strings.Repeat("pine ", 30))
	}
	putText(t, ix, 1, texts...)
	putText(t, ix, 2, slices.Repeat([]string{"pine"}, 20)...)
	hits, err := ix.Books(ctx, ParseQuery("owl "))
	if err != nil || len(hits) != 1 {
		t.Fatalf("%+v %v", hits, err)
	}
	if h := hits[0]; h.Count != 12 || len(h.Pages) != bestPages || h.Pages[0].Index != 11 {
		t.Fatalf("%+v", h)
	}
}

// The list is kept: the same query again is not searched again, until the
// index changes (or the entry ages out, see TestBookCache).
func TestBooksKeptUntilIndexChanges(t *testing.T) {
	ctx := context.Background()
	ix := openIndex(t)
	putText(t, ix, 1, "the owl", "quiet")
	putText(t, ix, 2, "quiet", "quiet", "quiet")
	a, _ := ix.Books(ctx, ParseQuery("owl"))
	b, _ := ix.Books(ctx, ParseQuery("owl"))
	if len(a) != 1 || &a[0] != &b[0] {
		t.Fatal("asked again: searched again")
	}
	putText(t, ix, 3, "an owl too", "quiet", "quiet")
	c, _ := ix.Books(ctx, ParseQuery("owl"))
	if len(c) != 2 {
		t.Fatalf("after a book was added: %+v", c)
	}
	if err := ix.Remove(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if d, _ := ix.Books(ctx, ParseQuery("owl")); len(d) != 1 || d[0].BookID != 3 {
		t.Fatalf("after a book was removed: %+v", d)
	}
}

func TestBookCache(t *testing.T) {
	var c bookCache
	t0 := time.Unix(1000, 0)
	one := []BookHit{{BookID: 1}}
	c.put("a", 1, t0, one)
	if h, ok := c.get("a", 1, t0.Add(time.Minute)); !ok || &h[0] != &one[0] {
		t.Fatal("not kept")
	}
	if _, ok := c.get("a", 2, t0); ok {
		t.Fatal("kept across an index change")
	}
	if _, ok := c.get("a", 1, t0.Add(cacheTTL)); ok {
		t.Fatal("kept too long")
	}
	for i := range cacheKeep {
		c.put(fmt.Sprint("q", i), 1, t0, nil)
	}
	if _, ok := c.get("a", 1, t0); ok {
		t.Fatalf("more than %d kept", cacheKeep)
	}
	if _, ok := c.get(fmt.Sprint("q", cacheKeep-1), 1, t0); !ok || len(c.entries) != cacheKeep {
		t.Fatalf("newest dropped: %d", len(c.entries))
	}
	// A put after an index change drops the older generation's entries.
	c.put("b", 2, t0, nil)
	if len(c.entries) != 1 {
		t.Fatalf("old entries kept: %d", len(c.entries))
	}
}

// Settle: a last word being typed that is on more than half the pages is
// taken whole; rarer words, finished queries and phrases are left alone.
func TestSettle(t *testing.T) {
	ctx := context.Background()
	ix := openIndex(t)
	putText(t, ix, 1, "the dragon", "then the knight", "the end", "there it was")
	cases := []struct {
		q      string
		prefix bool
	}{
		{"the", false},       // on 3 of 4 pages
		{"old the", false},   // last word decides
		{"drag", true},       // rare
		{"th", true},         // not a word at all: still a prefix
		{"the ", false},      // finished
		{`"the end"`, false}, // phrase: never a prefix
		{"the knig", true},
	}
	for _, c := range cases {
		q, err := ix.Settle(ctx, ParseQuery(c.q))
		if err != nil || q.Prefix != c.prefix {
			t.Errorf("Settle(%q).Prefix = %v, %v; want %v", c.q, q.Prefix, err, c.prefix)
		}
	}
	// Whole word: "then" and "there" no longer match.
	q, _ := ix.Settle(ctx, ParseQuery("the"))
	if n, _ := ix.pagesWith(ctx, q.Expr()); n != 3 {
		t.Fatalf("pages with the: %d", n)
	}
}

// BookPages stays right when a book's pages are not one run of rows (it
// looks only between the book's first and last row, then checks the book).
func TestBookPagesSplitRun(t *testing.T) {
	ctx := context.Background()
	ix := openIndex(t)
	putText(t, ix, 1, "owl one", "nothing")
	putText(t, ix, 2, "owl two", "owl three")
	// A late page of book 1 after book 2's rows.
	res, err := ix.db.Exec(`INSERT INTO pages(book_id, idx, title, chars) VALUES (1, 2, 'Late', 8)`)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if _, err := ix.db.Exec(`INSERT INTO text_fts(rowid, text) VALUES (?, 'late owl')`, id); err != nil {
		t.Fatal(err)
	}
	ps, err := ix.BookPages(ctx, 1, ParseQuery("owl"))
	if err != nil {
		t.Fatal(err)
	}
	var idx []int
	for _, p := range ps {
		idx = append(idx, p.Index)
	}
	if !reflect.DeepEqual(idx, []int{0, 2}) || ps[1].Title != "Late" {
		t.Fatalf("book 1 pages %+v", ps)
	}
	if ps, err := ix.BookPages(ctx, 9, ParseQuery("owl")); err != nil || ps == nil || len(ps) != 0 {
		t.Fatalf("unknown book: %v %v", ps, err)
	}
}

// A cancelled search stops with the context's error.
func TestSearchCancelled(t *testing.T) {
	ix := openIndex(t)
	putText(t, ix, 1, "owl")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ix.Books(ctx, ParseQuery("owl")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Books: %v", err)
	}
	if _, err := ix.BookPages(ctx, 1, ParseQuery("owl")); !errors.Is(err, context.Canceled) {
		t.Fatalf("BookPages: %v", err)
	}
}

// Search with a common word being typed: the word is taken whole (passages
// mark "the", never "then" or "there"); every matching book is listed, the
// most matching chapters first, and the next books come from the same list.
func TestServiceSearchCommonWord(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.addBook(t, 1, "Tides", bookEPUB("Tides",
		chapter{"One", "Then the tide turned. There was the sea."},
		chapter{"Two", "The gulls came back."}))
	h.addBook(t, 2, "Maps", bookEPUB("Maps", chapter{"Only", "Then they drew the map."}))
	h.addBook(t, 3, "Quiet", bookEPUB("Quiet", chapter{"Hush", "Nothing then, nothing there."}))
	if err := h.svc.enqueueStale(ctx, []int64{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	h.runJobs(t, 1)
	res, total, err := h.svc.Search(ctx, "the", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(res) != 1 || res[0].BookID != 1 || res[0].Pages != 2 || len(res[0].Snippets) != 2 {
		t.Fatalf("first page: %d %+v", total, res)
	}
	for _, r := range res {
		for _, s := range r.Snippets {
			if s.Title == "" {
				t.Errorf("no chapter title: %+v", s)
			}
			for _, p := range s.Parts {
				if p.Hit && strings.ToLower(strings.TrimSpace(p.Text)) != "the" {
					t.Errorf("marked %q", p.Text)
				}
			}
		}
	}
	more, total, err := h.svc.Search(ctx, "the", 1, 1)
	if err != nil || total != 2 || len(more) != 1 || more[0].BookID != 2 {
		t.Fatalf("show more: %d %+v %v", total, more, err)
	}
	// In one book too.
	ss, n, err := h.svc.SearchBook(ctx, 3, "the", 10)
	if err != nil || n != 0 || len(ss) != 0 {
		t.Fatalf("book 3: %d %+v %v", n, ss, err)
	}
	// A rare word is still a prefix while typed.
	if res, _, _ := h.svc.Search(ctx, "gul", 0, 10); len(res) != 1 || res[0].BookID != 1 {
		t.Fatalf("prefix: %+v", res)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := h.svc.Search(cctx, "gul", 0, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}
