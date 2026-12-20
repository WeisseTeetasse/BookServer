package content

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"bookserver/internal/epub/epubtest"
)

func TestIndexAndSearch(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ix, err := Open(ctx, filepath.Join(dir, "content.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, epubtest.Make(epubtest.Book{Title: name, Extra: text}), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := write("a.epub", "The dragon slept on its gold. Nobody woke the dragon.")
	b := write("b.epub", "A quiet book about gardens, with one dragon fruit.")
	for id, p := range map[int64]string{1: a, 2: b} {
		pages, err := Extract(p)
		if err != nil || len(pages) == 0 {
			t.Fatalf("extract %s: %v %v", p, pages, err)
		}
		if err := ix.Put(ctx, id, "sha", pages, nil); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := ix.Books(ctx, ParseQuery("dragon"))
	if err != nil || len(hits) != 2 || hits[0].BookID != 1 {
		t.Fatalf("books: %+v %v", hits, err)
	}
	if hits, _ := ix.Books(ctx, ParseQuery(`"dragon fruit"`)); len(hits) != 1 || hits[0].BookID != 2 {
		t.Fatalf("phrase: %+v", hits)
	}
	ss, n, err := Snippets(ctx, a, ParseQuery("dragon"), nil, SnippetOpts{Limit: 2, PerPage: 1, InOrder: true, Count: true})
	if err != nil || len(ss) != 0 || n != 0 {
		t.Fatalf("no pages: %v %d %v", ss, n, err)
	}
	pages, _ := ix.BookPages(ctx, 1, ParseQuery("dragon"))
	ss, n, err = Snippets(ctx, a, ParseQuery("dragon"), pages, SnippetOpts{Limit: 10, PerPage: 10, InOrder: true, Count: true})
	if err != nil || n != 1 || len(ss) != 1 {
		t.Fatalf("snippets: %+v %d %v", ss, n, err)
	}
	// Replacing and removing.
	if err := ix.Put(ctx, 1, "sha2", nil, nil); err != nil {
		t.Fatal(err)
	}
	if hits, _ := ix.Books(ctx, ParseQuery("dragon")); len(hits) != 1 {
		t.Fatalf("after replace: %+v", hits)
	}
	if err := ix.Remove(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if hits, _ := ix.Books(ctx, ParseQuery("dragon")); len(hits) != 0 {
		t.Fatalf("after remove: %+v", hits)
	}
	st, _ := ix.Stats(ctx)
	if st.Books != 1 {
		t.Fatalf("stats: %+v", st)
	}
}
