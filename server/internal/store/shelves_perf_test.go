package store

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// PERF-07: the batched shelf list gives the same counts and covers as
// reading each shelf on its own, for manual, smart, nested smart and
// re-sorted shelves.
func TestListShelvesMatchesEachShelf(t *testing.T) {
	s, ctx := shelfBenchStore(t, 120, 12)
	now := time.Now().UTC()
	// A smart shelf over a manual one, and an empty manual shelf.
	if _, err := s.CreateShelf(ctx, ShelfInput{Name: "Nested", Filter: &ShelfFilter{ShelfID: 1, Status: "read"}}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateShelf(ctx, ShelfInput{Name: "Empty"}, now); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListShelves(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 14 {
		t.Fatalf("got %d shelves", len(all))
	}
	for _, sh := range all {
		by, total, err := s.LibraryCounts(ctx, BookListQuery{ShelfID: sh.ID})
		if err != nil {
			t.Fatal(err)
		}
		items, _, err := s.ListBooks(ctx, BookListQuery{ShelfID: sh.ID, Sort: sh.Sort, Desc: sh.Desc, Limit: coversPerShelf})
		if err != nil {
			t.Fatal(err)
		}
		var want []int64
		for _, it := range items {
			want = append(want, it.ID)
		}
		if sh.BookCount != total || sh.ReadCount != by["read"] || !slices.Equal(coverIDs(sh.Covers), append([]int64{}, want...)) {
			t.Errorf("%s: list %d/%d %v, alone %d/%d %v", sh.Name, sh.BookCount, sh.ReadCount, coverIDs(sh.Covers), total, by["read"], want)
		}
		one, err := s.GetShelf(ctx, sh.ID)
		if err != nil || one.BookCount != sh.BookCount || !slices.Equal(coverIDs(one.Covers), coverIDs(sh.Covers)) {
			t.Errorf("%s: GetShelf %+v differs from the list (%v)", sh.Name, one, err)
		}
	}
}

// PERF-07: a book's shelves (one query for manual shelves, a single-row
// check per smart shelf) are exactly the shelves whose list holds it.
func TestBookShelvesMatchesLists(t *testing.T) {
	s, ctx := shelfBenchStore(t, 120, 12)
	if _, err := s.CreateShelf(ctx, ShelfInput{Name: "Nested", Filter: &ShelfFilter{ShelfID: 1, Status: "read"}}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListShelves(ctx)
	if err != nil {
		t.Fatal(err)
	}
	members := map[int64][]int64{}
	for _, sh := range all {
		members[sh.ID] = listIDs(t, s, BookListQuery{ShelfID: sh.ID, Limit: 1000})
	}
	for book := int64(1); book <= 121; book++ { // 121 does not exist
		got, err := s.BookShelves(ctx, book)
		if err != nil {
			t.Fatal(err)
		}
		var gotIDs, want []int64
		for _, r := range got {
			gotIDs = append(gotIDs, r.ID)
		}
		for _, sh := range all {
			if slices.Contains(members[sh.ID], book) {
				want = append(want, sh.ID)
			}
		}
		if !slices.Equal(gotIDs, want) {
			t.Fatalf("book %d: shelves %v, lists say %v", book, gotIDs, want)
		}
	}
}

// PERF-08: a move rewrites only the rows between the old and the new place;
// a move that changes nothing writes nothing, not even the shelf's time.
func TestShelfMoveWritesOnlyTheMovedRange(t *testing.T) {
	s, ctx, now := shelfStore(t)
	for i := 5; i <= 20; i++ {
		if _, err := s.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (?, ?, 'B', 'B', ?, ?)`,
			i, fmt.Sprint("u", i), now, now); err != nil {
			t.Fatal(err)
		}
	}
	var ids []int64
	for i := int64(1); i <= 20; i++ {
		ids = append(ids, i)
	}
	id, err := s.CreateShelf(ctx, ShelfInput{Name: "Big", BookIDs: ids}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.W.ExecContext(ctx, `CREATE TABLE shelf_writes (n INTEGER);
		INSERT INTO shelf_writes VALUES (0);
		CREATE TRIGGER count_shelf_writes AFTER UPDATE ON shelf_books BEGIN UPDATE shelf_writes SET n = n + 1; END;`); err != nil {
		t.Fatal(err)
	}
	writes := func() int {
		var n int
		if err := s.W.QueryRowContext(ctx, "SELECT n FROM shelf_writes").Scan(&n); err != nil {
			t.Fatal(err)
		}
		_, _ = s.W.ExecContext(ctx, "UPDATE shelf_writes SET n = 0")
		return n
	}
	later := now.Add(time.Hour)
	// Book 8 in front of book 4: books 4..8 change place, nothing else.
	if _, err := s.ChangeShelfBooks(ctx, id, ShelfMove, []int64{8}, 4, later); err != nil {
		t.Fatal(err)
	}
	if n := writes(); n != 5 {
		t.Fatalf("move wrote %d rows, want 5", n)
	}
	want := []int64{1, 2, 3, 8, 4, 5, 6, 7, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}
	if got := shelfOrder(t, s, id); !slices.Equal(got, want) {
		t.Fatalf("order %v", got)
	}
	sh, _ := s.GetShelf(ctx, id)
	if !sh.UpdatedAt.Equal(later) {
		t.Fatalf("a real move touches the shelf: %v", sh.UpdatedAt)
	}
	// The same move again, an unknown book and adding a book already there change nothing.
	evenLater := later.Add(time.Hour)
	if _, err := s.ChangeShelfBooks(ctx, id, ShelfMove, []int64{8}, 4, evenLater); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangeShelfBooks(ctx, id, ShelfMove, []int64{99}, 1, evenLater); err != nil {
		t.Fatal(err)
	}
	if ch, err := s.ChangeShelfBooks(ctx, id, ShelfAdd, []int64{3}, 0, evenLater); err != nil || len(ch) != 0 {
		t.Fatalf("re-add: %v %v", ch, err)
	}
	if ch, err := s.ChangeShelfBooks(ctx, id, ShelfRemove, []int64{99}, 0, evenLater); err != nil || len(ch) != 0 {
		t.Fatalf("remove unknown: %v %v", ch, err)
	}
	if n := writes(); n != 0 {
		t.Fatalf("no-op changes wrote %d rows", n)
	}
	if sh, _ = s.GetShelf(ctx, id); !sh.UpdatedAt.Equal(later) {
		t.Fatalf("no-op changes touched the shelf: %v", sh.UpdatedAt)
	}
	// Removing the last book rewrites nothing; removing the first shifts all the others.
	if _, err := s.ChangeShelfBooks(ctx, id, ShelfRemove, []int64{20}, 0, evenLater); err != nil {
		t.Fatal(err)
	}
	if n := writes(); n != 0 {
		t.Fatalf("removing the last book wrote %d rows", n)
	}
	if _, err := s.ChangeShelfBooks(ctx, id, ShelfRemove, []int64{1}, 0, evenLater); err != nil {
		t.Fatal(err)
	}
	if n := writes(); n != 18 {
		t.Fatalf("removing the first book wrote %d rows, want 18", n)
	}
}

// PERF-08: ordering shelves writes only those whose place changes.
func TestOrderShelvesWritesOnlyChanges(t *testing.T) {
	s, ctx, now := shelfStore(t)
	var ids []int64
	for i := 0; i < 6; i++ {
		id, err := s.CreateShelf(ctx, ShelfInput{Name: fmt.Sprint("S", i)}, now)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if _, err := s.W.ExecContext(ctx, `CREATE TABLE shelf_writes (n INTEGER);
		INSERT INTO shelf_writes VALUES (0);
		CREATE TRIGGER count_shelf_writes AFTER UPDATE OF position ON shelves BEGIN UPDATE shelf_writes SET n = n + 1; END;`); err != nil {
		t.Fatal(err)
	}
	// Swap the first two.
	if err := s.OrderShelves(ctx, []int64{ids[1], ids[0]}); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = s.W.QueryRowContext(ctx, "SELECT n FROM shelf_writes").Scan(&n)
	if n != 2 {
		t.Fatalf("swap wrote %d shelves, want 2", n)
	}
	all, _ := s.ListShelves(ctx)
	var got []int64
	for _, sh := range all {
		got = append(got, sh.ID)
	}
	if want := append([]int64{ids[1], ids[0]}, ids[2:]...); !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
}
