package search

import (
	"context"
	"slices"
	"testing"
	"time"

	"bookserver/internal/store"
)

// BS-57: the search panel's "All N books in the library" opens the library
// with the same text. The library's search must find every book the global
// search found (tags, ISBN typed with hyphens, letters without accents,
// word prefixes), and count at least as many.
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
		items, n, err := s.ListBooks(ctx, store.BookListQuery{Q: q, Limit: 100})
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
		counts, all, err := s.LibraryCounts(ctx, store.BookListQuery{Q: q})
		if err != nil || all != n {
			t.Errorf("%q: counts say %d (%v, %v), the list %d", q, all, counts, err, n)
		}
	}

	// Punctuation alone is no index match and no error.
	if _, _, err := s.ListBooks(ctx, store.BookListQuery{Q: `" * - (`, Limit: 10}); err != nil {
		t.Errorf("punctuation: %v", err)
	}
}

// Pass 4, finding 6: a library search saved as a smart shelf is the same
// search. Its count, read count, books, covers, the shelves named on a
// book's page and the ids its Kobo collection is made from are all what the
// library shows for that text, also inside another smart shelf.
func TestSmartShelfMatchesLibrarySearch(t *testing.T) {
	ctx := context.Background()
	s := seed(t)
	now := time.Now().UTC()
	if _, err := s.W.Exec(`INSERT INTO reading_states (book_id, status, updated_at) VALUES (1, 'read', ?)`, now); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		q    string
		want []int64
	}{
		{"978-0-547-77374-2", []int64{1}}, // ISBN as printed
		{"9780547773742", []int64{1}},
		{"978 0547773742", []int64{1}},
		{"le guin tombs", []int64{2}},       // words from author and title
		{"earthsea le guin", []int64{1, 2}}, // series and author
		{"guin 9780547773742", []int64{1}},  // author and ISBN
		{"guin gothic", nil},                // every word must match
		{"gothic", []int64{3}},              // tag
		{"bronte eyre", []int64{3}},         // without the accent
	} {
		lib, n, err := s.ListBooks(ctx, store.BookListQuery{Q: tc.q, Limit: 100})
		if err != nil {
			t.Fatalf("%q: %v", tc.q, err)
		}
		if got := sortedIDs(lib); !slices.Equal(got, tc.want) || n != len(tc.want) {
			t.Errorf("%q: the library has %v (%d), want %v", tc.q, got, n, tc.want)
		}
		by, _, err := s.LibraryCounts(ctx, store.BookListQuery{Q: tc.q})
		if err != nil {
			t.Fatal(err)
		}

		id, err := s.CreateShelf(ctx, store.ShelfInput{Name: tc.q, Filter: &store.ShelfFilter{Q: tc.q}}, now)
		if err != nil {
			t.Fatal(err)
		}
		outer, err := s.CreateShelf(ctx, store.ShelfInput{Name: "On " + tc.q, Filter: &store.ShelfFilter{ShelfID: id}}, now)
		if err != nil {
			t.Fatal(err)
		}
		for _, shelf := range []int64{id, outer} {
			items, n, err := s.ListBooks(ctx, store.BookListQuery{ShelfID: shelf, Limit: 100})
			if err != nil {
				t.Fatal(err)
			}
			if got := sortedIDs(items); !slices.Equal(got, tc.want) || n != len(tc.want) {
				t.Errorf("%q: shelf %d lists %v (%d), want %v", tc.q, shelf, got, n, tc.want)
			}
			sh, err := s.GetShelf(ctx, shelf)
			if err != nil {
				t.Fatal(err)
			}
			if sh.BookCount != len(tc.want) || sh.ReadCount != by["read"] || len(sh.Covers) != len(tc.want) {
				t.Errorf("%q: shelf %d says %d books, %d read, %d covers; want %d, %d, %d", tc.q, shelf,
					sh.BookCount, sh.ReadCount, len(sh.Covers), len(tc.want), by["read"], len(tc.want))
			}
			ids, err := s.ShelfBookIDs(ctx, shelf)
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(ids)
			if !slices.Equal(ids, tc.want) {
				t.Errorf("%q: shelf %d goes to the Kobo with %v, want %v", tc.q, shelf, ids, tc.want)
			}
			for book := int64(1); book <= 3; book++ {
				on, err := s.BookShelves(ctx, book)
				if err != nil {
					t.Fatal(err)
				}
				named := slices.ContainsFunc(on, func(r store.ShelfRefItem) bool { return r.ID == shelf })
				if named != slices.Contains(tc.want, book) {
					t.Errorf("%q: book %d says it is on shelf %d: %v", tc.q, book, shelf, named)
				}
			}
		}
	}
	all, err := s.ListShelves(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range all {
		one, err := s.GetShelf(ctx, sh.ID)
		if err != nil || one.BookCount != sh.BookCount || len(one.Covers) != len(sh.Covers) {
			t.Errorf("shelf %q: %d books in the overview, %d on its own (%v)", sh.Name, sh.BookCount, one.BookCount, err)
		}
	}
}

func sortedIDs(items []store.BookListItem) []int64 {
	var out []int64
	for _, it := range items {
		out = append(out, it.ID)
	}
	slices.Sort(out)
	return out
}
