package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// shelfBenchStore is the pass-2 review's shelf fixture: n books (authors,
// series, reading states) and the given number of shelves, two thirds
// manual with 40 books each, one third smart.
func shelfBenchStore(tb testing.TB, books, shelves int) (*Store, context.Context) {
	tb.Helper()
	ctx := context.Background()
	s := openTest(tb)
	now := time.Now().UTC()
	tx, err := s.W.BeginTx(ctx, nil)
	if err != nil {
		tb.Fatal(err)
	}
	statuses := []string{"want", "reading", "read", "dnf"}
	for i := 1; i <= books; i++ {
		at := now.Add(-time.Duration(i) * time.Minute)
		if _, err := tx.ExecContext(ctx, `INSERT INTO authors (id, name, sort_name) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
			(i+1)/2, fmt.Sprint("Writer ", (i+1)/2), fmt.Sprint("Writer ", (i+1)/2)); err != nil {
			tb.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, language, cover_version, added_at, updated_at)
			VALUES (?, ?, ?, ?, 'en', 1, ?, ?)`, i, fmt.Sprint("u", i), fmt.Sprint("Forest Journey ", i), fmt.Sprint("Forest Journey ", i), at, at); err != nil {
			tb.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO book_authors (book_id, author_id) VALUES (?, ?)`, i, (i+1)/2); err != nil {
			tb.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO reading_states (book_id, status, rating, updated_at) VALUES (?, ?, ?, ?)`,
			i, statuses[i%4], float64(i%5+1), now); err != nil {
			tb.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
	for k := 0; k < shelves; k++ {
		if k%3 == 2 {
			f := &ShelfFilter{Status: statuses[k%4]}
			if k%2 == 0 {
				f = &ShelfFilter{Q: "Journey 1", MinRating: 2}
			}
			if _, err := s.CreateShelf(ctx, ShelfInput{Name: fmt.Sprint("Smart ", k), Filter: f}, now); err != nil {
				tb.Fatal(err)
			}
			continue
		}
		var ids []int64
		for j := 0; j < 40; j++ {
			ids = append(ids, int64((k*37+j*11)%books+1))
		}
		in := ShelfInput{Name: fmt.Sprint("Shelf ", k), BookIDs: ids}
		if k%2 == 1 {
			in.Sort = "title"
		}
		if _, err := s.CreateShelf(ctx, in, now); err != nil {
			tb.Fatal(err)
		}
	}
	return s, ctx
}

func BenchmarkListShelves(b *testing.B) {
	for _, n := range []int{21, 100} {
		b.Run(fmt.Sprint(n, "shelves"), func(b *testing.B) {
			s, ctx := shelfBenchStore(b, 420, n)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := s.ListShelves(ctx); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkBookShelves(b *testing.B) {
	for _, n := range []int{21, 100} {
		b.Run(fmt.Sprint(n, "shelves"), func(b *testing.B) {
			s, ctx := shelfBenchStore(b, 420, n)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := s.BookShelves(ctx, int64(i%420+1)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// One move on a 400-book shelf.
func BenchmarkShelfMove(b *testing.B) {
	s, ctx := shelfBenchStore(b, 420, 0)
	now := time.Now().UTC()
	var ids []int64
	for j := int64(1); j <= 400; j++ {
		ids = append(ids, j)
	}
	id, err := s.CreateShelf(ctx, ShelfInput{Name: "Big", BookIDs: ids}, now)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.ChangeShelfBooks(ctx, id, ShelfMove, []int64{int64(i%400 + 1)}, int64((i+7)%400+1), now); err != nil {
			b.Fatal(err)
		}
	}
}
