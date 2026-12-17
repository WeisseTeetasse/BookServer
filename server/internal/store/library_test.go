package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"bookserver/internal/store/dbq"
)

func seedLibrary(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s := openTest(t)
	now := time.Now().UTC()
	_, err := s.W.ExecContext(ctx, `
		INSERT INTO series (id, name, sort_name) VALUES (1, 'Earthsea', 'Earthsea');
		INSERT INTO authors (id, name, sort_name) VALUES (1, 'Ursula K. Le Guin', 'Le Guin, Ursula K.'), (2, 'Andy Weir', 'Weir, Andy');
		INSERT INTO books (id, uuid, title, sort_title, series_id, series_index, cover_version, added_at, updated_at) VALUES
			(1, 'u1', 'A Wizard of Earthsea', 'Wizard of Earthsea, A', 1, 1, 1, ?1, ?1),
			(2, 'u2', 'The Tombs of Atuan', 'Tombs of Atuan, The', 1, 2, 1, ?1, ?1),
			(3, 'u3', 'The Dispossessed', 'Dispossessed, The', NULL, NULL, 0, ?1, ?1),
			(4, 'u4', 'The Martian', 'Martian, The', NULL, NULL, 1, ?2, ?2);
		INSERT INTO book_authors (book_id, author_id) VALUES (1, 1), (2, 1), (3, 1), (4, 2);
		INSERT INTO reading_states (book_id, status, updated_at) VALUES (1, 'read', ?1), (2, 'reading', ?1);`,
		now, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// LibraryCounts counts books per status (no row = want) and ignores the status filter.
func TestLibraryCounts(t *testing.T) {
	s := seedLibrary(t)
	ctx := context.Background()
	by, total, err := s.LibraryCounts(ctx, BookListQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if total != 4 || by["read"] != 1 || by["reading"] != 1 || by["want"] != 2 || by["dnf"] != 0 {
		t.Fatalf("counts = %v total %d", by, total)
	}
	by, total, _ = s.LibraryCounts(ctx, BookListQuery{AuthorID: 1, Status: "read"}) // status is ignored
	if total != 3 || by["want"] != 1 {
		t.Fatalf("author counts = %v total %d", by, total)
	}
}

// Author and series tiles: counts, read counts, covers in series order, search and sorts.
func TestListAuthorsAndSeries(t *testing.T) {
	s := seedLibrary(t)
	ctx := context.Background()

	as, err := s.ListAuthors(ctx, GroupQuery{Sort: "name"})
	if err != nil {
		t.Fatal(err)
	}
	if len(as) != 2 || as[0].Name != "Ursula K. Le Guin" || as[0].BookCount != 3 || as[0].ReadCount != 1 {
		t.Fatalf("authors = %+v", as)
	}
	// Covers: series order first, books without a cover last.
	if len(as[0].Covers) != 3 || as[0].Covers[0].BookID != 1 || as[0].Covers[2].BookID != 3 {
		t.Fatalf("covers = %+v", as[0].Covers)
	}
	as, _ = s.ListAuthors(ctx, GroupQuery{Sort: "added"})
	if as[0].Name != "Andy Weir" {
		t.Fatalf("sort added: %+v", as)
	}
	as, _ = s.ListAuthors(ctx, GroupQuery{Q: "weir"})
	if len(as) != 1 || as[0].ID != 2 {
		t.Fatalf("search: %+v", as)
	}
	as, _ = s.ListAuthors(ctx, GroupQuery{ID: 2})
	if len(as) != 1 || len(as[0].Covers) != 1 {
		t.Fatalf("by id: %+v", as)
	}

	ss, err := s.ListSeries(ctx, GroupQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 || ss[0].BookCount != 2 || ss[0].ReadCount != 1 || len(ss[0].Authors) != 1 || len(ss[0].Covers) != 2 {
		t.Fatalf("series = %+v", ss)
	}
	ss, _ = s.ListSeries(ctx, GroupQuery{Q: "guin"}) // matches by author
	if len(ss) != 1 {
		t.Fatalf("series search by author: %+v", ss)
	}
	ss, _ = s.ListSeries(ctx, GroupQuery{ID: 99})
	if len(ss) != 0 {
		t.Fatalf("missing series: %+v", ss)
	}
}

// UpdateReadingState: progress starts reading, read sets progress 1 and the finish date, want clears them.
func TestUpdateReadingState(t *testing.T) {
	s := seedLibrary(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	get := func(id int64) (st string, p, r sql.NullFloat64, started, finished sql.NullTime) {
		t.Helper()
		err := s.R.QueryRowContext(ctx, `SELECT status, progress, rating, started_at, finished_at
			FROM reading_states WHERE book_id = ?`, id).Scan(&st, &p, &r, &started, &finished)
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	str := func(v string) *string { return &v }
	num := func(v float64) *float64 { return &v }

	// Progress on a book you want to read starts reading it.
	if err := s.UpdateReadingState(ctx, 3, ReadingUpdate{Progress: num(0.25)}, now); err != nil {
		t.Fatal(err)
	}
	if st, p, _, started, _ := get(3); st != "reading" || p.Float64 != 0.25 || !started.Valid {
		t.Fatalf("progress: %s %v %v", st, p, started)
	}

	// Finishing sets progress and the finish date; rating rounds to half steps.
	if err := s.UpdateReadingState(ctx, 3, ReadingUpdate{Status: str("read"), Rating: num(4.3)}, now); err != nil {
		t.Fatal(err)
	}
	if st, p, r, _, fin := get(3); st != "read" || p.Float64 != 1 || r.Float64 != 4.5 || !fin.Valid {
		t.Fatalf("read: %s %v %v %v", st, p, r, fin)
	}

	// Rating 0 clears it; going back to want clears progress and dates.
	if err := s.UpdateReadingState(ctx, 3, ReadingUpdate{Status: str("want"), Rating: num(0)}, now); err != nil {
		t.Fatal(err)
	}
	if st, p, r, started, fin := get(3); st != "want" || p.Valid || r.Valid || started.Valid || fin.Valid {
		t.Fatalf("want: %s %v %v %v %v", st, p, r, started, fin)
	}

	if err := s.UpdateReadingState(ctx, 999, ReadingUpdate{Status: str("read")}, now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing book: %v", err)
	}
}

// Author and series tiles restricted to ids (search results): only those,
// with their covers; an empty id list matches nothing; "books" sorts by
// book count.
func TestGroupsByIDs(t *testing.T) {
	s := seedLibrary(t)
	ctx := context.Background()
	as, err := s.ListAuthors(ctx, GroupQuery{IDs: []int64{2, 99}})
	if err != nil || len(as) != 1 || as[0].ID != 2 || len(as[0].Covers) != 1 || as[0].Covers[0].BookID != 4 {
		t.Fatalf("authors by ids: %+v %v", as, err)
	}
	if as, _ = s.ListAuthors(ctx, GroupQuery{IDs: []int64{}}); len(as) != 0 {
		t.Fatalf("empty ids: %+v", as)
	}
	if as, _ = s.ListAuthors(ctx, GroupQuery{Sort: "books"}); len(as) != 2 || as[0].ID != 1 {
		t.Fatalf("by book count: %+v", as)
	}
	ss, err := s.ListSeries(ctx, GroupQuery{IDs: []int64{1}, Sort: "books"})
	if err != nil || len(ss) != 1 || len(ss[0].Covers) != 2 || ss[0].Covers[0].BookID != 1 || len(ss[0].Authors) != 1 || ss[0].Authors[0].ID != 1 {
		t.Fatalf("series by ids: %+v %v", ss, err)
	}
	if ss, _ = s.ListSeries(ctx, GroupQuery{IDs: []int64{}}); len(ss) != 0 {
		t.Fatalf("empty ids: %+v", ss)
	}
	if ss, _ = s.ListSeries(ctx, GroupQuery{ID: 1, Sort: "added"}); len(ss) != 1 || ss[0].Name != "Earthsea" {
		t.Fatalf("series by id: %+v", ss)
	}
}

// InTx commits when fn succeeds and rolls everything back when it fails.
func TestInTx(t *testing.T) {
	s := seedLibrary(t)
	ctx := context.Background()
	count := func() int {
		var n int
		s.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM tags`).Scan(&n)
		return n
	}
	err := s.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		if _, err := q.UpsertTag(ctx, "kept"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO tags (name) VALUES ('also kept')`)
		return err
	})
	if err != nil || count() != 2 {
		t.Fatalf("commit: %v, %d tags", err, count())
	}
	boom := errors.New("boom")
	err = s.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		if _, err := q.UpsertTag(ctx, "dropped"); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) || count() != 2 {
		t.Fatalf("rollback: %v, %d tags", err, count())
	}
}
