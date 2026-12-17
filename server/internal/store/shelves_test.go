package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func shelfStore(t *testing.T) (*Store, context.Context, time.Time) {
	t.Helper()
	ctx := context.Background()
	s := openTest(t)
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -60)
	_, err := s.W.ExecContext(ctx, `
		INSERT INTO authors (id, name, sort_name) VALUES (1, 'Ursula K. Le Guin', 'Le Guin, Ursula K.'), (2, 'Iain M. Banks', 'Banks, Iain M.');
		INSERT INTO books (id, uuid, title, sort_title, language, added_at, updated_at) VALUES
			(1, 'u1', 'A Wizard of Earthsea', 'Wizard of Earthsea, A', 'en', ?, ?),
			(2, 'u2', 'The Dispossessed', 'Dispossessed, The', 'en-GB', ?, ?),
			(3, 'u3', 'Excession', 'Excession', 'de', ?, ?),
			(4, 'u4', 'Look to Windward', 'Look to Windward', 'en', ?, ?);
		INSERT INTO book_authors (book_id, author_id) VALUES (1, 1), (2, 1), (3, 2), (4, 2);
		INSERT INTO reading_states (book_id, status, rating, updated_at) VALUES (1, 'read', 5, ?), (3, 'read', 3.5, ?), (4, 'reading', NULL, ?);`,
		old, old, old, old, now, now, now, now, now, now, now)
	if err != nil {
		t.Fatal(err)
	}
	return s, ctx, now
}

func listIDs(t *testing.T, s *Store, q BookListQuery) []int64 {
	t.Helper()
	items, total, err := s.ListBooks(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	out := []int64{}
	for _, it := range items {
		out = append(out, it.ID)
	}
	if total != len(out) {
		t.Fatalf("total %d, items %v", total, out)
	}
	return out
}

// A manual shelf keeps its books in its own order through add, move and remove; names are unique; delete works.
func TestManualShelf(t *testing.T) {
	s, ctx, now := shelfStore(t)
	id, err := s.CreateShelf(ctx, ShelfInput{Name: "Comfort reads", BookIDs: []int64{3, 1, 99}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateShelf(ctx, ShelfInput{Name: "comfort READS"}, now); !errors.As(err, new(InvalidError)) {
		t.Fatalf("duplicate name: %v", err)
	}
	if got := listIDs(t, s, BookListQuery{ShelfID: id, Sort: "shelf"}); !slices.Equal(got, []int64{3, 1}) {
		t.Fatalf("shelf order %v", got)
	}
	if _, err := s.ChangeShelfBooks(ctx, id, ShelfAdd, []int64{4, 2, 1}, 1, now); err != nil {
		t.Fatal(err)
	}
	if got := listIDs(t, s, BookListQuery{ShelfID: id, Sort: "shelf"}); !slices.Equal(got, []int64{3, 4, 2, 1}) {
		t.Fatalf("after add %v", got)
	}
	if _, err := s.ChangeShelfBooks(ctx, id, ShelfMove, []int64{1, 3}, 4, now); err != nil {
		t.Fatal(err)
	}
	if got := listIDs(t, s, BookListQuery{ShelfID: id, Sort: "shelf"}); !slices.Equal(got, []int64{1, 3, 4, 2}) {
		t.Fatalf("after move %v", got)
	}
	if _, err := s.ChangeShelfBooks(ctx, id, ShelfMove, []int64{1}, 0, now); err != nil {
		t.Fatal(err)
	}
	if got := listIDs(t, s, BookListQuery{ShelfID: id, Sort: "shelf", Desc: true}); !slices.Equal(got, []int64{1, 2, 4, 3}) {
		t.Fatalf("after move to end, reversed %v", got)
	}
	if _, err := s.ChangeShelfBooks(ctx, id, ShelfRemove, []int64{4, 2}, 0, now); err != nil {
		t.Fatal(err)
	}
	sh, err := s.GetShelf(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if sh.Kind != "manual" || sh.Sort != "shelf" || sh.BookCount != 2 || sh.ReadCount != 2 || len(sh.Covers) != 2 {
		t.Fatalf("shelf %+v", sh)
	}
	refs, err := s.BookShelves(ctx, 3)
	if err != nil || len(refs) != 1 || refs[0].ID != id {
		t.Fatalf("book shelves %v %v", refs, err)
	}
	if err := s.DeleteShelf(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetShelf(ctx, id); !errors.Is(err, ErrShelfNotFound) {
		t.Fatalf("deleted shelf: %v", err)
	}
}

// A smart shelf is a saved library filter, may refer to another shelf, and loops match nothing.
func TestSmartShelf(t *testing.T) {
	s, ctx, now := shelfStore(t)
	fav, err := s.CreateShelf(ctx, ShelfInput{Name: "Loved", Filter: &ShelfFilter{MinRating: 4}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := listIDs(t, s, BookListQuery{ShelfID: fav}); !slices.Equal(got, []int64{1}) {
		t.Fatalf("rating >= 4: %v", got)
	}
	en, _ := s.CreateShelf(ctx, ShelfInput{Name: "English", Kind: "smart", Filter: &ShelfFilter{Language: "EN"}}, now)
	if got := listIDs(t, s, BookListQuery{ShelfID: en, Sort: "title"}); !slices.Equal(got, []int64{2, 4, 1}) {
		t.Fatalf("language en: %v", got)
	}
	recent, _ := s.CreateShelf(ctx, ShelfInput{Name: "New", Filter: &ShelfFilter{AddedWithinDays: 30}}, now)
	if got := listIDs(t, s, BookListQuery{ShelfID: recent, Sort: "title"}); !slices.Equal(got, []int64{3, 4}) {
		t.Fatalf("added within 30 days: %v", got)
	}
	// A smart shelf on another shelf, plus the library's own filters on top.
	manual, _ := s.CreateShelf(ctx, ShelfInput{Name: "Banks", BookIDs: []int64{3, 4}}, now)
	read, _ := s.CreateShelf(ctx, ShelfInput{Name: "Banks, finished", Filter: &ShelfFilter{ShelfID: manual, Status: "read"}}, now)
	if got := listIDs(t, s, BookListQuery{ShelfID: read}); !slices.Equal(got, []int64{3}) {
		t.Fatalf("nested: %v", got)
	}
	if got := listIDs(t, s, BookListQuery{ShelfID: en, Status: "reading"}); !slices.Equal(got, []int64{4}) {
		t.Fatalf("smart + status: %v", got)
	}
	// Loops match nothing instead of recursing forever.
	a, _ := s.CreateShelf(ctx, ShelfInput{Name: "A", Filter: &ShelfFilter{}}, now)
	b, _ := s.CreateShelf(ctx, ShelfInput{Name: "B", Filter: &ShelfFilter{ShelfID: a}}, now)
	if err := s.UpdateShelf(ctx, a, ShelfPatch{Filter: &ShelfFilter{ShelfID: b}}, now); err != nil {
		t.Fatal(err)
	}
	if got := listIDs(t, s, BookListQuery{ShelfID: a}); len(got) != 0 {
		t.Fatalf("loop: %v", got)
	}
	if _, err := s.ChangeShelfBooks(ctx, fav, ShelfAdd, []int64{2}, 0, now); !errors.As(err, new(InvalidError)) {
		t.Fatalf("adding to smart shelf: %v", err)
	}
	if err := s.UpdateShelf(ctx, a, ShelfPatch{Filter: &ShelfFilter{ShelfID: a}}, now); !errors.As(err, new(InvalidError)) {
		t.Fatalf("self reference: %v", err)
	}
	ids, err := s.ShelfBookIDs(ctx, fav)
	if err != nil || !slices.Equal(ids, []int64{1}) {
		t.Fatalf("ShelfBookIDs %v %v", ids, err)
	}
	refs, _ := s.BookShelves(ctx, 1)
	if len(refs) != 2 || refs[0].ID != fav || refs[1].ID != en {
		t.Fatalf("book 1 shelves %v", refs)
	}
}

// OrderShelves puts the listed shelves first; StatusShelves are the four reading statuses.
func TestOrderShelves(t *testing.T) {
	s, ctx, now := shelfStore(t)
	a, _ := s.CreateShelf(ctx, ShelfInput{Name: "A"}, now)
	b, _ := s.CreateShelf(ctx, ShelfInput{Name: "B"}, now)
	c, _ := s.CreateShelf(ctx, ShelfInput{Name: "C"}, now)
	if err := s.OrderShelves(ctx, []int64{c, a}); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListShelves(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := []int64{}
	for _, sh := range all {
		got = append(got, sh.ID)
	}
	if !slices.Equal(got, []int64{c, a, b}) {
		t.Fatalf("order %v", got)
	}
	st, err := s.StatusShelves(ctx)
	if err != nil || len(st) != 4 || st[0].Status != "want" || st[0].BookCount != 1 || st[2].BookCount != 2 {
		t.Fatalf("status shelves %+v %v", st, err)
	}
}
