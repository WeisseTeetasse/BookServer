package store

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

const shuffleBooks = 300

func seedShuffle(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	for i := 1; i <= shuffleBooks; i++ {
		addShuffleBook(t, s, i)
	}
	return s
}

func addShuffleBook(t *testing.T, s *Store, id int) {
	t.Helper()
	if _, err := s.W.ExecContext(context.Background(), `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at)
		VALUES (?, ?, ?, ?, '2026-12-01 10:00:00', '2026-12-01 10:00:00')`,
		id, fmt.Sprintf("u%d", id), fmt.Sprintf("Book %d", id), fmt.Sprintf("Book %d", id)); err != nil {
		t.Fatal(err)
	}
}

func shuffled(t *testing.T, s *Store, seed int64) []int64 {
	t.Helper()
	return listIDs(t, s, BookListQuery{Sort: "random", Seed: seed, Limit: 1000})
}

// One seed is one order: loading it page by page gives every book exactly
// once, in the same order as loading it whole.
func TestListBooksRandomPages(t *testing.T) {
	s := seedShuffle(t)
	for _, seed := range []int64{0, 1, 42, -7, 1 << 40} {
		whole := shuffled(t, s, seed)
		var paged []int64
		for off := 0; off < shuffleBooks; off += 70 {
			items, total, err := s.ListBooks(context.Background(), BookListQuery{Sort: "random", Seed: seed, Offset: off, Limit: 70})
			if err != nil || total != shuffleBooks {
				t.Fatalf("seed %d offset %d: total %d, %v", seed, off, total, err)
			}
			for _, it := range items {
				paged = append(paged, it.ID)
			}
		}
		if !slices.Equal(paged, whole) {
			t.Errorf("seed %d: the pages differ from the whole list", seed)
		}
		seen := slices.Clone(paged)
		slices.Sort(seen)
		if n := len(slices.Compact(seen)); n != shuffleBooks {
			t.Errorf("seed %d: %d different books over all pages, want %d", seed, n, shuffleBooks)
		}
	}
}

// Other seeds give other orders, none of them simply by id, and the
// direction does not matter.
func TestListBooksRandomSeeds(t *testing.T) {
	s := seedShuffle(t)
	firsts := map[int64]bool{}
	for seed := int64(0); seed < 20; seed++ {
		ids := shuffled(t, s, seed)
		if slices.IsSorted(ids) {
			t.Errorf("seed %d: in id order, not shuffled", seed)
		}
		firsts[ids[0]] = true
		desc := listIDs(t, s, BookListQuery{Sort: "random", Seed: seed, Desc: true, Limit: 1000})
		if !slices.Equal(desc, ids) {
			t.Errorf("seed %d: desc changes the order", seed)
		}
	}
	// 20 fair draws of 300 books repeat now and then, but hardly ever this often.
	if len(firsts) < 12 {
		t.Errorf("20 seeds put only %d different books first", len(firsts))
	}
}

// Adding and deleting books, or filtering, leaves the others in their order,
// so a list being scrolled does not jump when the library changes.
func TestListBooksRandomStable(t *testing.T) {
	s := seedShuffle(t)
	before := shuffled(t, s, 9)
	addShuffleBook(t, s, shuffleBooks+1)
	gone := before[10]
	if _, err := s.W.ExecContext(context.Background(), "DELETE FROM books WHERE id = ?", gone); err != nil {
		t.Fatal(err)
	}
	after := slices.DeleteFunc(shuffled(t, s, 9), func(id int64) bool { return id == shuffleBooks+1 })
	want := slices.DeleteFunc(slices.Clone(before), func(id int64) bool { return id == gone })
	if !slices.Equal(after, want) {
		t.Error("the remaining books changed places")
	}

	few := []int64{3, 50, 120, 200, 299}
	got := listIDs(t, s, BookListQuery{Sort: "random", Seed: 9, IDs: few, Limit: 1000})
	want = slices.DeleteFunc(slices.Clone(want), func(id int64) bool { return !slices.Contains(few, id) })
	if !slices.Equal(got, want) {
		t.Errorf("filtered: %v, want %v", got, want)
	}
}
