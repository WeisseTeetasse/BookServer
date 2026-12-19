package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

// filterNow is "now" for the library filter tests (AddedWithinDays).
var filterNow = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

// seedFilters makes a small library that every filter and sort can tell
// apart:
//
//	id title                 series      lang   published added    status      rating authors
//	1  A Wizard of Earthsea  Earthsea #1 en     1968      -100d    read        5      Le Guin
//	2  The Tombs of Atuan    Earthsea #2 en-GB  1971      -50d     reading     3.5    Le Guin
//	3  Consider Phlebas      Culture #1  en_US  1987      -10d     dnf         2      Banks
//	4  Die Brücke (Roman)    -           de-AT  -         -5d      want (row)  -      Muster
//	5  Der Prozess           -           DE     1925      -1d      (no row)    -      Muster
//	6  100% Pure_Fiction     -           dex    2001-05   -2h      (no row)    -      Muster, Le Guin
//	7  Excession             Culture #5  en     1996      -30d-1h  read        4.5    Banks
func seedFilters(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s := openTest(t)
	ago := func(d time.Duration) time.Time { return filterNow.Add(-d) }
	day := 24 * time.Hour
	_, err := s.W.ExecContext(ctx, `
		INSERT INTO series (id, name, sort_name) VALUES (1, 'Earthsea', 'Earthsea'), (2, 'Culture', 'Culture');
		INSERT INTO authors (id, name, sort_name) VALUES
			(1, 'Ursula K. Le Guin', 'Le Guin, Ursula K.'), (2, 'Iain M. Banks', 'Banks, Iain M.'), (3, 'Max Muster', 'Muster, Max');
		INSERT INTO books (id, uuid, title, sort_title, subtitle, language, series_id, series_index, published_date, added_at, updated_at) VALUES
			(1, 'u1', 'A Wizard of Earthsea', 'Wizard of Earthsea, A', NULL, 'en', 1, 1, '1968', ?1, ?1),
			(2, 'u2', 'The Tombs of Atuan', 'Tombs of Atuan, The', NULL, 'en-GB', 1, 2, '1971', ?2, ?2),
			(3, 'u3', 'Consider Phlebas', 'Consider Phlebas', NULL, 'en_US', 2, 1, '1987', ?3, ?3),
			(4, 'u4', 'Die Brücke', 'Brücke, Die', 'Roman', 'de-AT', NULL, NULL, NULL, ?4, ?4),
			(5, 'u5', 'Der Prozess', 'Prozess, Der', NULL, 'DE', NULL, NULL, '1925', ?5, ?5),
			(6, 'u6', '100% Pure_Fiction', '100% Pure_Fiction', NULL, 'dex', NULL, NULL, '2001-05', ?6, ?6),
			(7, 'u7', 'Excession', 'Excession', NULL, 'en', 2, 5, '1996', ?7, ?7);
		INSERT INTO book_authors (book_id, author_id, position) VALUES
			(1, 1, 0), (2, 1, 0), (3, 2, 0), (7, 2, 0), (4, 3, 0), (5, 3, 0), (6, 3, 0), (6, 1, 1);
		INSERT INTO reading_states (book_id, status, rating, updated_at) VALUES
			(1, 'read', 5, ?1), (2, 'reading', 3.5, ?1), (3, 'dnf', 2, ?1), (4, 'want', NULL, ?1), (7, 'read', 4.5, ?1);`,
		ago(100*day), ago(50*day), ago(10*day), ago(5*day), ago(day), ago(2*time.Hour), ago(30*day+time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// ListBooks applies each library filter (q, status with "no row = want",
// author, series, ids, shelf, minimum rating, language with region tags
// and escaped wildcards, added within N days) and their combination.
func TestListBooksFilters(t *testing.T) {
	s := seedFilters(t)
	if _, err := s.W.Exec(`
		INSERT INTO hc_books (id, title, fetched_at) VALUES (101, 'a', ?1), (102, 'b', ?1), (104, 'd', ?1), (900, 'not owned', ?1);
		UPDATE books SET hardcover_id = 100 + id WHERE id IN (1, 2, 4);
		INSERT INTO hc_lists (id, name, own, fetched_at) VALUES (10, 'Up Next', 1, ?1), (11, 'Other', 0, ?1);
		INSERT INTO hc_list_books (list_id, hc_book_id, position) VALUES (10, 104, 1), (10, 900, 2), (10, 101, 3), (11, 102, 1);`, filterNow); err != nil {
		t.Fatal(err)
	}
	sorted := func(q BookListQuery) []int64 {
		t.Helper()
		q.Sort, q.Now = "title", filterNow
		got := listIDs(t, s, q)
		slices.Sort(got)
		return got
	}
	for _, tc := range []struct {
		name string
		q    BookListQuery
		want []int64
	}{
		{"everything", BookListQuery{}, []int64{1, 2, 3, 4, 5, 6, 7}},
		{"q matches title and series", BookListQuery{Q: "earthsea"}, []int64{1, 2}},
		{"q matches any author", BookListQuery{Q: "le guin"}, []int64{1, 2, 6}},
		{"q terms all match", BookListQuery{Q: "guin atuan"}, []int64{2}},
		{"q matches subtitle", BookListQuery{Q: "roman"}, []int64{4}},
		{"q percent is literal", BookListQuery{Q: "%"}, []int64{6}},
		{"q underscore is literal", BookListQuery{Q: "_"}, []int64{6}},
		{"q blank is no filter", BookListQuery{Q: "   "}, []int64{1, 2, 3, 4, 5, 6, 7}},
		{"status want includes books without a row", BookListQuery{Status: "want"}, []int64{4, 5, 6}},
		{"status reading", BookListQuery{Status: "reading"}, []int64{2}},
		{"status read", BookListQuery{Status: "read"}, []int64{1, 7}},
		{"status dnf", BookListQuery{Status: "dnf"}, []int64{3}},
		{"author", BookListQuery{AuthorID: 1}, []int64{1, 2, 6}},
		{"second author counts", BookListQuery{AuthorID: 3}, []int64{4, 5, 6}},
		{"series", BookListQuery{SeriesID: 2}, []int64{3, 7}},
		{"ids", BookListQuery{IDs: []int64{3, 1, 99}}, []int64{1, 3}},
		{"empty ids match nothing", BookListQuery{IDs: []int64{}}, []int64{}},
		{"missing shelf matches nothing", BookListQuery{ShelfID: 999}, []int64{}},
		{"min rating 4", BookListQuery{MinRating: 4}, []int64{1, 7}},
		{"min rating 3.5 is inclusive", BookListQuery{MinRating: 3.5}, []int64{1, 2, 7}},
		{"language en with regions", BookListQuery{Language: "en"}, []int64{1, 2, 3, 7}},
		{"language ignores case", BookListQuery{Language: " EN "}, []int64{1, 2, 3, 7}},
		{"language de matches de-AT and DE, not dex", BookListQuery{Language: "de"}, []int64{4, 5}},
		{"language with region", BookListQuery{Language: "de-at"}, []int64{4}},
		{"language percent is literal", BookListQuery{Language: "d%"}, []int64{}},
		{"language underscore is literal", BookListQuery{Language: "e_"}, []int64{}},
		{"added within 30 days", BookListQuery{AddedWithinDays: 30}, []int64{3, 4, 5, 6}},
		{"added within 1 day", BookListQuery{AddedWithinDays: 1}, []int64{5, 6}},
		{"Hardcover list: only its books in the library", BookListQuery{HardcoverListID: 10}, []int64{1, 4}},
		{"another Hardcover list", BookListQuery{HardcoverListID: 11}, []int64{2}},
		{"missing Hardcover list matches nothing", BookListQuery{HardcoverListID: 999}, []int64{}},
		{"Hardcover list and status", BookListQuery{HardcoverListID: 10, Status: "read"}, []int64{1}},
		{"combined", BookListQuery{Status: "read", AuthorID: 2}, []int64{7}},
		{"combined with language", BookListQuery{Language: "en", MinRating: 4, Q: "excession"}, []int64{7}},
	} {
		if got := sorted(tc.q); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// AddedWithinDays counts back from BookListQuery.Now, not the wall clock.
func TestListBooksAddedWithinUsesNow(t *testing.T) {
	s := seedFilters(t)
	later := filterNow.AddDate(0, 0, 21)
	got := listIDs(t, s, BookListQuery{AddedWithinDays: 30, Now: later, Sort: "added"})
	if want := []int64{4, 5, 6}; !slices.Equal(got, want) {
		t.Fatalf("21 days later: got %v, want %v", got, want)
	}
}

// Every sort works in both directions; books without a series or a
// published date come last either way.
func TestListBooksSorts(t *testing.T) {
	s := seedFilters(t)
	for _, tc := range []struct {
		sort string
		desc bool
		want []int64
	}{
		{"title", false, []int64{6, 4, 3, 7, 5, 2, 1}},
		{"title", true, []int64{1, 2, 5, 7, 3, 4, 6}},
		{"added", false, []int64{1, 2, 7, 3, 4, 5, 6}},
		{"added", true, []int64{6, 5, 4, 3, 7, 2, 1}},
		{"", true, []int64{6, 5, 4, 3, 7, 2, 1}},      // default: added
		{"shelf", true, []int64{6, 5, 4, 3, 7, 2, 1}}, // without a manual shelf: like added
		{"author", false, []int64{3, 7, 2, 1, 6, 4, 5}},
		{"series", false, []int64{3, 7, 1, 2, 4, 5, 6}},
		{"series", true, []int64{2, 1, 7, 3, 4, 5, 6}},
		{"published", false, []int64{5, 1, 2, 3, 7, 6, 4}},
		{"published", true, []int64{6, 7, 3, 2, 1, 5, 4}},
	} {
		got := listIDs(t, s, BookListQuery{Sort: tc.sort, Desc: tc.desc})
		if !slices.Equal(got, tc.want) {
			t.Errorf("sort %q desc=%v: got %v, want %v", tc.sort, tc.desc, got, tc.want)
		}
	}
	// Author descending: the authors' order reverses (first author counts).
	items, _, err := s.ListBooks(context.Background(), BookListQuery{Sort: "author", Desc: true})
	if err != nil {
		t.Fatal(err)
	}
	var firsts []string
	for _, it := range items {
		if n := it.Authors[0].Name; len(firsts) == 0 || firsts[len(firsts)-1] != n {
			firsts = append(firsts, n)
		}
	}
	if want := []string{"Max Muster", "Ursula K. Le Guin", "Iain M. Banks"}; !slices.Equal(firsts, want) {
		t.Fatalf("author desc groups: %v, want %v", firsts, want)
	}
}

// Paging returns the requested slice and the total of all matches.
func TestListBooksPaging(t *testing.T) {
	s := seedFilters(t)
	ctx := context.Background()
	page := func(q BookListQuery) ([]int64, int) {
		t.Helper()
		items, total, err := s.ListBooks(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		ids := []int64{}
		for _, it := range items {
			ids = append(ids, it.ID)
		}
		return ids, total
	}
	all := []int64{6, 4, 3, 7, 5, 2, 1}
	for _, tc := range []struct{ offset, limit, from, to int }{
		{0, 3, 0, 3}, {3, 3, 3, 6}, {6, 3, 6, 7}, {10, 3, 7, 7},
	} {
		ids, total := page(BookListQuery{Sort: "title", Offset: tc.offset, Limit: tc.limit})
		if total != 7 || !slices.Equal(ids, all[tc.from:tc.to]) {
			t.Errorf("offset %d limit %d: %v total %d, want %v total 7", tc.offset, tc.limit, ids, total, all[tc.from:tc.to])
		}
	}
	ids, total := page(BookListQuery{Status: "want", Sort: "title", Limit: 2})
	if total != 3 || !slices.Equal(ids, []int64{6, 4}) {
		t.Fatalf("filtered page: %v total %d, want [6 4] total 3", ids, total)
	}
}

// Each list item carries its series, reading state and authors in order.
func TestListBooksItemFields(t *testing.T) {
	s := seedFilters(t)
	items, _, err := s.ListBooks(context.Background(), BookListQuery{IDs: []int64{2, 6}, Sort: "title"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("items: %+v", items)
	}
	six, two := items[0], items[1]
	if six.ID != 6 || six.Status != "want" || six.Rating.Valid || six.SeriesID.Valid ||
		len(six.Authors) != 2 || six.Authors[0].Name != "Max Muster" || six.Authors[1].Name != "Ursula K. Le Guin" {
		t.Fatalf("book 6: %+v", six)
	}
	if two.ID != 2 || two.UUID != "u2" || two.Status != "reading" || two.Rating.Float64 != 3.5 ||
		two.SeriesName.String != "Earthsea" || two.SeriesIndex.Float64 != 2 || !two.AddedAt.Equal(filterNow.AddDate(0, 0, -50)) {
		t.Fatalf("book 2: %+v", two)
	}
}

// LibraryCounts counts every status (zero when none) for the same filters
// as the list, ignoring the status filter itself.
func TestLibraryCountsWithFilters(t *testing.T) {
	s := seedFilters(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		q     BookListQuery
		want  map[string]int
		total int
	}{
		{"all", BookListQuery{}, map[string]int{"want": 3, "reading": 1, "read": 2, "dnf": 1}, 7},
		{"language en", BookListQuery{Language: "en", Status: "want"}, map[string]int{"want": 0, "reading": 1, "read": 2, "dnf": 1}, 4},
		{"author 3", BookListQuery{AuthorID: 3}, map[string]int{"want": 3, "reading": 0, "read": 0, "dnf": 0}, 3},
		{"nothing", BookListQuery{Q: "zzz"}, map[string]int{"want": 0, "reading": 0, "read": 0, "dnf": 0}, 0},
	} {
		by, total, err := s.LibraryCounts(ctx, tc.q)
		if err != nil {
			t.Fatal(err)
		}
		if total != tc.total || len(by) != 4 {
			t.Errorf("%s: total %d, counts %v; want total %d", tc.name, total, by, tc.total)
		}
		for st, n := range tc.want {
			if by[st] != n {
				t.Errorf("%s: %s = %d, want %d", tc.name, st, by[st], n)
			}
		}
	}
}

// Languages lists base languages (lower case, region dropped), most books
// first, and leaves out books without a language.
func TestLanguages(t *testing.T) {
	s := seedFilters(t)
	ctx := context.Background()
	now := filterNow
	if _, err := s.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, language, added_at, updated_at)
		VALUES (8, 'u8', 'No language', 'No language', NULL, ?, ?), (9, 'u9', 'Blank', 'Blank', '  ', ?, ?)`, now, now, now, now); err != nil {
		t.Fatal(err)
	}
	got, err := s.Languages(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []LanguageCount{{"en", 4}, {"de", 2}, {"dex", 1}}
	if !slices.Equal(got, want) {
		t.Fatalf("languages %v, want %v", got, want)
	}
	// Every listed language, used as a filter, finds exactly its books.
	for _, lc := range got {
		if _, n, _ := s.ListBooks(ctx, BookListQuery{Language: lc.Language}); n != lc.BookCount {
			t.Errorf("filter %q finds %d books, listed with %d", lc.Language, n, lc.BookCount)
		}
	}
}
