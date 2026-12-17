package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

// The search indexes follow every change by triggers: SearchBooks finds
// books by title, author, series, ISBN digits and tags (title before tags),
// counts all matches beyond the limit, and forgets deleted books;
// SearchNames finds authors and series that have books, and shelves.
func TestSearchIndexes(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	_, err := s.W.ExecContext(ctx, `
		INSERT INTO series (id, name, sort_name) VALUES (1, 'Arrakis Cycle', 'Arrakis Cycle'), (2, 'Empty Series', 'Empty Series');
		INSERT INTO authors (id, name, sort_name) VALUES (1, 'Frank Herbert', 'Herbert, Frank'), (2, 'Nobody Wrote', 'Wrote, Nobody');
		INSERT INTO books (id, uuid, title, sort_title, isbn, series_id, added_at, updated_at) VALUES
			(1, 'u1', 'Dune', 'Dune', '978-0-441-17271-9', 1, ?1, ?1),
			(2, 'u2', 'Dune Messiah', 'Dune Messiah', NULL, 1, ?1, ?1),
			(3, 'u3', 'Sandworms', 'Sandworms', NULL, NULL, ?1, ?1);
		INSERT INTO book_authors (book_id, author_id, position) VALUES (1, 1, 0), (2, 1, 0);
		INSERT INTO tags (id, name) VALUES (1, 'Dune');
		INSERT INTO book_tags (book_id, tag_id) VALUES (3, 1);
		INSERT INTO shelves (id, name, kind, position, created_at, updated_at) VALUES (1, 'Dune shelf', 'manual', 1, ?1, ?1);`, at)
	if err != nil {
		t.Fatal(err)
	}
	books := func(match string, limit int) ([]int64, int) {
		t.Helper()
		docs, total, err := s.SearchBooks(ctx, match, limit)
		if err != nil {
			t.Fatalf("%q: %v", match, err)
		}
		ids := []int64{}
		for _, d := range docs {
			ids = append(ids, d.ID)
		}
		return ids, total
	}
	ids, total := books("dune", 10)
	if total != 3 || len(ids) != 3 || ids[2] != 3 {
		t.Fatalf("dune: %v of %d (the tag-only match last)", ids, total)
	}
	if ids, total = books("dune", 1); total != 3 || len(ids) != 1 {
		t.Fatalf("limit 1: %v of %d", ids, total)
	}
	if ids, _ = books("herbert", 10); !slices.Equal(sorted(ids), []int64{1, 2}) {
		t.Fatalf("author: %v", ids)
	}
	if ids, _ = books("arrakis", 10); !slices.Equal(sorted(ids), []int64{1, 2}) {
		t.Fatalf("series: %v", ids)
	}
	docs, _, _ := s.SearchBooks(ctx, "isbn:9780441172719", 10)
	if len(docs) != 1 || docs[0].ID != 1 || docs[0].ISBN != "9780441172719" || docs[0].Authors != "Frank Herbert" || docs[0].Series != "Arrakis Cycle" {
		t.Fatalf("isbn digits: %+v", docs)
	}
	if ids, total = books("nothinglikethis", 10); total != 0 || len(ids) != 0 {
		t.Fatalf("no match: %v %d", ids, total)
	}

	// Changes reach the index without anyone telling it.
	if _, err := s.W.ExecContext(ctx, `UPDATE authors SET name = 'F. Herbert' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if docs, _, _ = s.SearchBooks(ctx, "isbn:9780441172719", 10); len(docs) != 1 || docs[0].Authors != "F. Herbert" {
		t.Fatalf("after renaming the author: %+v", docs)
	}
	if _, err := s.W.ExecContext(ctx, `DELETE FROM books WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if ids, total = books("messiah", 10); total != 0 {
		t.Fatalf("deleted book still found: %v", ids)
	}

	hits, err := s.SearchNames(ctx, "dune OR arrakis OR herbert OR empty OR nobody", 10)
	if err != nil {
		t.Fatal(err)
	}
	got := map[[2]int64]string{}
	for _, h := range hits {
		got[[2]int64{int64(h.Kind), h.ID}] = h.Name
	}
	want := map[[2]int64]string{
		{NameAuthor, 1}: "F. Herbert", {NameSeries, 1}: "Arrakis Cycle", {NameShelf, 1}: "Dune shelf",
	}
	if len(got) != len(want) {
		t.Fatalf("names %v, want %v (authors and series without books left out)", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("name %v = %q, want %q", k, got[k], v)
		}
	}
}

func sorted(ids []int64) []int64 {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}
