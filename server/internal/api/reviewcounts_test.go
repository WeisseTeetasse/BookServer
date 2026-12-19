package api

import (
	"context"
	"fmt"
	"testing"

	"bookserver/internal/epub/epubtest"
	"bookserver/internal/review"
)

// The nav badge asks for counts only (PERF-06), and the review page asks
// for the kinds it shows, so an item behind many items of another kind is
// still found (BS-37).
func TestReviewCountsAndKindFilter(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	files := map[string][]byte{}
	for i := 0; i < 4; i++ {
		files[fmt.Sprintf("b%d.epub", i)] = epubtest.Make(epubtest.Book{Title: fmt.Sprintf("Book %d", i), Authors: []string{fmt.Sprintf("Author %d", i)}})
	}
	e.uploadBooks(files)
	var page BookPage
	e.must(200, "GET", "/api/books?limit=10", nil, &page)
	if len(page.Items) != 4 {
		t.Fatalf("books: %d", len(page.Items))
	}
	// Three older duplicates first, then one book to rate.
	for i, b := range page.Items {
		kind := "duplicate"
		if i == 3 {
			kind = review.KindRate
		}
		if _, err := review.AddTx(ctx, e.st.WQ, review.Item{Kind: kind, BookID: b.Id}); err != nil {
			t.Fatal(err)
		}
	}

	var counts ReviewCounts
	e.must(200, "GET", "/api/review/counts", nil, &counts)
	if counts.Total != 4 || counts.ByKind["duplicate"] != 3 || counts.ByKind[review.KindRate] != 1 {
		t.Fatalf("counts: %+v", counts)
	}

	// Only the first items in all: the one to rate is not among them, but
	// asking for its kind finds it, with the counts of the whole queue.
	var q ReviewPage
	e.must(200, "GET", "/api/review?limit=2", nil, &q)
	if len(q.Items) != 2 || q.Items[0].Kind != "duplicate" || q.Items[1].Kind != "duplicate" {
		t.Fatalf("first two: %+v", q.Items)
	}
	e.must(200, "GET", "/api/review?limit=2&kind="+review.KindRate+",hardcover.match", nil, &q)
	if len(q.Items) != 1 || q.Items[0].Kind != review.KindRate || q.Total != 4 || q.ByKind["duplicate"] != 3 {
		t.Fatalf("by kind: %+v", q)
	}
}
