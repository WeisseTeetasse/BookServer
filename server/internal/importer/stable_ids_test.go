package importer

// Stable ids (pass-2 review BS-16, BS-17): a deleted row's id is never
// handed out again, so a late action on an old id cannot hit a new row.

import (
	"context"
	"testing"

	"bookserver/internal/epub/epubtest"
)

// BS-16: a resolved review item's id does not come back for the next
// duplicate, so a late decision made on the old card fails instead of acting
// on the new item (keepOld would delete the wrong incoming book).
func TestReviewItemIDNotReused(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.importFiles(t, "", upload{"Dune.epub", dune("a")})
	first := e.importFiles(t, "", upload{"b.epub", dune("b")}).Imported[0]
	if first.ReviewItemID == 0 {
		t.Fatal("the second Dune got no review item")
	}
	if _, err := e.rq.Resolve(ctx, first.ReviewItemID, ActionKeepBoth, nil); err != nil {
		t.Fatal(err)
	}
	second := e.importFiles(t, "", upload{"c.epub", dune("c")}).Imported[0]
	if second.ReviewItemID == 0 {
		t.Fatal("the third Dune got no review item")
	}
	if second.ReviewItemID <= first.ReviewItemID {
		t.Fatalf("new review item %d, want an id above the resolved item %d", second.ReviewItemID, first.ReviewItemID)
	}
	// The browser that still shows the first card now sends keepOld.
	if _, err := e.rq.Resolve(ctx, first.ReviewItemID, ActionKeepOld, nil); err == nil {
		t.Error("a decision on the resolved item was accepted")
	}
	if _, err := e.st.RQ.GetBook(ctx, second.BookID); err != nil {
		t.Errorf("the stale decision removed book %d: %v", second.BookID, err)
	}
}

// BS-17: deleting the newest book and importing another gives the new book
// a new id, so a delayed DELETE /books/{old id} cannot remove it.
func TestBookIDNotReused(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.importFiles(t, "", upload{"Dune.epub", dune("a")})
	other := epubtest.Make(epubtest.Book{Title: "Hyperion", Authors: []string{"Dan Simmons"}, Language: "en"})
	gone := e.importFiles(t, "", upload{"Hyperion.epub", other}).Imported[0].BookID
	if err := e.im.DeleteBook(ctx, gone); err != nil {
		t.Fatal(err)
	}
	third := epubtest.Make(epubtest.Book{Title: "Solaris", Authors: []string{"Stanislaw Lem"}, Language: "en"})
	n := e.importFiles(t, "", upload{"Solaris.epub", third}).Imported[0].BookID
	if n <= gone {
		t.Fatalf("Solaris got id %d, want an id above the deleted book's %d", n, gone)
	}
	if err := e.im.DeleteBook(ctx, gone); err == nil {
		t.Error("deleting the old id again succeeded")
	}
	if _, err := e.st.RQ.GetBook(ctx, n); err != nil {
		t.Errorf("Solaris is gone after a stale delete: %v", err)
	}
}
