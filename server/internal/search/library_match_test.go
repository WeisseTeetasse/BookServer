package search

import (
	"context"
	"slices"
	"testing"

	"bookserver/internal/store"
)

// BS-57: the search panel's "All N books in the library" opens the library
// with the same text. The library's search must find every book the global
// search found (tags, ISBN typed with hyphens, letters without accents,
// word prefixes), and count at least as many; smart shelf rules (plain Q)
// stay on title, subtitle, author and series.
func TestLibrarySearchFindsWhatGlobalSearchFinds(t *testing.T) {
	ctx := context.Background()
	s := seed(t)
	svc := &Service{Store: s}
	for _, q := range []string{"gothic", "978-0-547-77374-2", "9780547773742", "bronte", "le gu", "earth", "wiz earth", "eyre"} {
		res, err := svc.Search(ctx, q, KindBook, 100)
		if err != nil {
			t.Fatal(err)
		}
		var want []int64
		total := 0
		for _, g := range res.Groups {
			total = g.Total
			for _, h := range g.Hits {
				want = append(want, h.Book.ID)
			}
		}
		if len(want) == 0 {
			t.Fatalf("%q: the global search found nothing; the fixture is wrong", q)
		}
		items, n, err := s.ListBooks(ctx, store.BookListQuery{Q: q, QIndexed: true, Limit: 100})
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		var got []int64
		for _, it := range items {
			got = append(got, it.ID)
		}
		for _, id := range want {
			if !slices.Contains(got, id) {
				t.Errorf("%q: the library lost book %d (global %v, library %v)", q, id, want, got)
			}
		}
		if n < total {
			t.Errorf("%q: library counts %d, global search %d", q, n, total)
		}
		counts, all, err := s.LibraryCounts(ctx, store.BookListQuery{Q: q, QIndexed: true})
		if err != nil || all != n {
			t.Errorf("%q: counts say %d (%v, %v), the list %d", q, all, counts, err, n)
		}
	}

	// Smart shelf rules keep their meaning: a tag or an ISBN is not a word of the title, author or series.
	for _, q := range []string{"gothic", "978-0-547-77374-2"} {
		if items, _, err := s.ListBooks(ctx, store.BookListQuery{Q: q, Limit: 100}); err != nil || len(items) != 0 {
			t.Errorf("plain Q %q: got %d books (%v), want none", q, len(items), err)
		}
	}
	// Punctuation alone is no index match and no error.
	if _, _, err := s.ListBooks(ctx, store.BookListQuery{Q: `" * - (`, QIndexed: true, Limit: 10}); err != nil {
		t.Errorf("punctuation: %v", err)
	}
}
