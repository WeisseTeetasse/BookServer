package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// A search on the author or series tiles reads covers (and a series' authors)
// only for the groups it found, not for the whole library (W5-B). Without a
// filter every group is found and all of them get covers.
func TestGroupSearchReadsOnlyMatches(t *testing.T) {
	s := seedLibrary(t)
	ctx := context.Background()
	now := time.Now().UTC()
	// 40 more authors with a series and two books each, none matching the searches below.
	var q strings.Builder
	for i := 0; i < 40; i++ {
		a, sr, b := 100+i, 100+i, 1000+2*i
		fmt.Fprintf(&q, `INSERT INTO authors (id, name, sort_name) VALUES (%d, 'Filler Author %d', 'Author %d, Filler');
			INSERT INTO series (id, name, sort_name) VALUES (%d, 'Filler Saga %d', 'Filler Saga %d');
			INSERT INTO books (id, uuid, title, sort_title, series_id, series_index, cover_version, added_at, updated_at) VALUES
				(%d, 'f%d', 'Filler %d', 'Filler %d', %d, 1, 1, ?1, ?1), (%d, 'f%d', 'Filler %d', 'Filler %d', %d, 2, 1, ?1, ?1);
			INSERT INTO book_authors (book_id, author_id) VALUES (%d, %d), (%d, %d);`,
			a, i, i, sr, i, i, b, b, b, b, sr, b+1, b+1, b+1, b+1, sr, b, a, b+1, a)
	}
	if _, err := s.W.ExecContext(ctx, q.String(), now); err != nil {
		t.Fatal(err)
	}
	read := map[string]int{}
	s.groupRows = func(what string, n int) { read[what] += n }

	as, err := s.ListAuthors(ctx, GroupQuery{Q: "weir"})
	if err != nil || len(as) != 1 || as[0].ID != 2 || len(as[0].Covers) != 1 || as[0].Covers[0].BookID != 4 {
		t.Fatalf("author search: %+v %v", as, err)
	}
	if read["author covers"] != 1 {
		t.Fatalf("author search read %d cover rows, want 1 (only Andy Weir's book)", read["author covers"])
	}

	clear(read)
	ss, err := s.ListSeries(ctx, GroupQuery{Q: "earthsea"})
	if err != nil || len(ss) != 1 || ss[0].ID != 1 || len(ss[0].Covers) != 2 || len(ss[0].Authors) != 1 || ss[0].Authors[0].ID != 1 {
		t.Fatalf("series search: %+v %v", ss, err)
	}
	if read["series covers"] != 2 || read["series authors"] != 1 {
		t.Fatalf("series search read %v, want 2 cover rows and 1 author row (Earthsea only)", read)
	}

	// Search by author name on series, and a search for a list of ids that
	// mostly don't exist.
	clear(read)
	if ss, _ = s.ListSeries(ctx, GroupQuery{Q: "guin"}); len(ss) != 1 || ss[0].ID != 1 || len(ss[0].Covers) != 2 {
		t.Fatalf("series by author: %+v", ss)
	}
	if read["series covers"] != 2 || read["series authors"] != 1 {
		t.Fatalf("series by author read %v, want 2 and 1", read)
	}
	clear(read)
	if as, _ = s.ListAuthors(ctx, GroupQuery{IDs: []int64{2, 99}, Q: "andy"}); len(as) != 1 || read["author covers"] != 1 {
		t.Fatalf("ids and search: %+v read %v", as, read)
	}

	// No filter: every group is found and every one gets its covers.
	clear(read)
	if as, _ = s.ListAuthors(ctx, GroupQuery{}); len(as) != 42 || read["author covers"] != 4+80 {
		t.Fatalf("all authors: %d, read %v", len(as), read)
	}
	for _, a := range as {
		if len(a.Covers) == 0 {
			t.Fatalf("author %d has no covers", a.ID)
		}
	}
	clear(read)
	if ss, _ = s.ListSeries(ctx, GroupQuery{}); len(ss) != 41 || read["series covers"] != 82 || read["series authors"] != 41 {
		t.Fatalf("all series: %d, read %v", len(ss), read)
	}
}
