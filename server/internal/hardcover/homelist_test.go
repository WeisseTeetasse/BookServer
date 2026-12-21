package hardcover

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/store/storetest"
)

func TestAutomaticSource(t *testing.T) {
	want := ListSource{Key: SourceWant, Kind: "status"}
	cases := []struct {
		name string
		srcs []ListSource
		out  string
	}{
		{"nothing but want", []ListSource{want}, SourceWant},
		{"up next wins", []ListSource{want, {Key: "list:1", Kind: "list", Name: "Favourites", Own: true}, {Key: "list:2", Kind: "list", Name: "My Upnext", Own: true}}, "list:2"},
		{"first own list", []ListSource{want, {Key: "list:3", Kind: "list", Name: "Followed"}, {Key: "list:4", Kind: "list", Name: "Mine", Own: true}}, "list:4"},
		{"followed only", []ListSource{want, {Key: "list:5", Kind: "list", Name: "Followed"}}, "list:5"},
	}
	for _, c := range cases {
		if got := automaticSource(c.srcs); got != c.out {
			t.Errorf("%s: got %s, want %s", c.name, got, c.out)
		}
	}
}

// sourceIDs is the Hardcover ids of the books, in order; it also checks that positions count from 1.
func sourceIDs(t *testing.T, books []ListSourceBook) []int64 {
	t.Helper()
	ids := []int64{}
	for i, b := range books {
		if b.Position != i+1 {
			t.Errorf("book %d: position %d, want %d", b.Book.ID, b.Position, i+1)
		}
		ids = append(ids, b.Book.ID)
	}
	return ids
}

// Want to read: date added, else last changed, newest first; equal dates by
// last change (none last), then id; books without any date last. Total and
// owned count every book, however few are returned.
func TestWantSourceOrderAndTotals(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	day := func(d int) *time.Time { x := time.Date(2026, 12, d, 9, 0, 0, 0, time.UTC); return &x }
	frac := func(d int, ns int) *time.Time { x := day(d).Add(time.Duration(ns)); return &x }
	rows := []struct {
		id             int64
		added, changed *time.Time
	}{
		{1, day(5), nil},
		{2, nil, day(6)}, // last changed stands in for the date added
		{3, nil, nil},
		{4, day(5), day(7)}, // ties with 1; a known last change goes first
		{5, day(5), day(8)}, // ties with 4; changed later
		{6, frac(5, 500_000_000), nil},
		{7, frac(5, 50_000_000), nil},
		{9, day(4), day(3)},
		{8, day(4), day(3)}, // ties with 9 in everything: the lower id first
		{10, nil, nil},
		{11, day(1), day(20)}, // changed lately, but added long ago
	}
	want := []int64{2, 6, 7, 5, 4, 1, 8, 9, 11, 3, 10}
	var ubs []UserBook
	for _, r := range rows {
		if r.id != 11 { // 11: its details are not fetched yet
			execSQL(t, f.st, `INSERT INTO hc_books (id, title, authors, fetched_at) VALUES (?, ?, '["Ann"]', ?)`, r.id, fmt.Sprintf("Wanted %d", r.id), t0)
		}
		ubs = append(ubs, UserBook{ID: r.id + 1000, BookID: r.id, Status: "want", DateAdded: r.added, UpdatedAt: r.changed})
	}
	ubs = append(ubs, UserBook{ID: 2000, BookID: 99, Status: "read", DateAdded: day(19)})
	if err := f.svc.saveUserBooks(ctx, ubs, time.Now().UTC(), false); err != nil { // dates stored as a refresh stores them
		t.Fatal(err)
	}
	f.linked(t, 1, 10, 0) // owned, and the last one
	f.linked(t, 2, 10, 0) // a second copy counts once
	f.linked(t, 3, 2, 0)

	for _, limit := range []int{0, 1, 4, len(want), 50} {
		src, books, total, owned, err := f.svc.ListSourceBooks(ctx, SourceWant, limit)
		if err != nil {
			t.Fatal(err)
		}
		exp := want
		if limit > 0 && limit < len(want) {
			exp = want[:limit]
		}
		if got := sourceIDs(t, books); !slices.Equal(got, exp) {
			t.Errorf("limit %d: %v, want %v", limit, got, exp)
		}
		if total != len(want) || src.BooksCount != len(want) || owned != 2 {
			t.Errorf("limit %d: total %d, count %d, owned %d; want %d, %d, 2", limit, total, src.BooksCount, owned, len(want), len(want))
		}
	}
	_, books, _, _, err := f.svc.ListSourceBooks(ctx, SourceWant, 0)
	if err != nil {
		t.Fatal(err)
	}
	if b := books[0].Book; b.Title != "Wanted 2" || fmt.Sprint(b.Authors) != "[Ann]" || fmt.Sprint(b.LibraryBookIDs) != "[3]" {
		t.Errorf("details of the first book: %+v", b)
	}
	if b := books[8].Book; b.ID != 11 || b.Title != "" {
		t.Errorf("a book without details: %+v", b)
	}
}

// A list: list position, equal positions by title, numbered from 1 whatever
// the stored positions are; entries without details are left out and not
// counted. The same books in the same order as the whole list (List).
func TestListSourceOrderAndTotals(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	execSQL(t, f.st, `INSERT INTO hc_lists (id, name, books_count, own, fetched_at) VALUES (7, 'Mine', 9, 1, ?), (8, 'Empty', 4, 1, ?)`, t0, t0)
	for _, e := range []struct {
		id    int64
		title string
		pos   int
	}{{21, "Beta", 20}, {22, "Alpha", 20}, {23, "Zulu", 3}, {24, "Same", 30}, {25, "Same", 30}, {26, "Last", 41}} {
		execSQL(t, f.st, `INSERT INTO hc_books (id, title, fetched_at) VALUES (?, ?, ?)`, e.id, e.title, t0)
		execSQL(t, f.st, `INSERT INTO hc_list_books (list_id, hc_book_id, position) VALUES (7, ?, ?)`, e.id, e.pos)
	}
	execSQL(t, f.st, `INSERT INTO hc_list_books (list_id, hc_book_id, position) VALUES (7, 29, 1)`) // no details yet
	f.linked(t, 1, 26, 0)
	f.linked(t, 2, 29, 0)
	execSQL(t, f.st, `DELETE FROM hc_books WHERE id = 29`)

	want := []int64{23, 22, 21, 24, 25, 26}
	for _, limit := range []int{0, 2, 4, 6, 50} {
		src, books, total, owned, err := f.svc.ListSourceBooks(ctx, "list:7", limit)
		if err != nil {
			t.Fatal(err)
		}
		exp := want
		if limit > 0 && limit < len(want) {
			exp = want[:limit]
		}
		if got := sourceIDs(t, books); !slices.Equal(got, exp) {
			t.Errorf("limit %d: %v, want %v", limit, got, exp)
		}
		if total != 6 || src.BooksCount != 6 || owned != 1 {
			t.Errorf("limit %d: total %d, count %d, owned %d; want 6, 6, 1", limit, total, src.BooksCount, owned)
		}
	}
	_, entries, err := f.svc.List(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	var whole []int64
	for _, e := range entries {
		whole = append(whole, e.Book.ID)
	}
	if !slices.Equal(whole, want) {
		t.Errorf("the whole list is %v, the widget has %v", whole, want)
	}
	if _, books, total, owned, err := f.svc.ListSourceBooks(ctx, "list:8", 5); err != nil || len(books) != 0 || total != 0 || owned != 0 {
		t.Errorf("empty list: %v %v %d %d", err, books, total, owned)
	}
}

// A widget's 12 books out of a long Want to read status:
//
//	go test ./internal/hardcover -run '^$' -bench HomeList -benchmem
func BenchmarkHomeList(b *testing.B) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, filepath.Join(b.TempDir(), "t.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	svc := &Service{Store: st}
	tx, err := st.W.Begin()
	if err != nil {
		b.Fatal(err)
	}
	long := strings.Repeat("A long description. ", 60)
	for i := 1; i <= 1000; i++ {
		if _, err := tx.Exec(`INSERT INTO hc_books (id, title, authors, description, fetched_at) VALUES (?, ?, '["Ann"]', ?, ?)`, i, fmt.Sprint("Book ", i), long, t0); err != nil {
			b.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO hc_user_books (hc_book_id, user_book_id, status, date_added, fetched_at) VALUES (?, ?, 'want', ?, ?)`,
			i, i, t0.Add(time.Duration(i*7919%1000)*time.Hour), t0); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	for _, limit := range []int{12, 0} {
		b.Run(fmt.Sprintf("want=1000/limit=%d", limit), func(b *testing.B) {
			for range b.N {
				if _, _, total, _, err := svc.ListSourceBooks(ctx, SourceWant, limit); err != nil || total != 1000 {
					b.Fatal(total, err)
				}
			}
		})
	}
}
