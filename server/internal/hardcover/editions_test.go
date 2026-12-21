package hardcover

import "testing"

func TestEditionLinkOrder(t *testing.T) {
	f := newSyncFixture(t)
	f.linked(t, 2, 100, 200)
	f.linked(t, 1, 101, 200)
	for range 2 {
		if _, err := f.svc.SetMatch(t.Context(), 1, 100); err != nil {
			t.Fatal(err)
		}
	}
	if count(t, f.st, "SELECT count(*) FROM review_items WHERE kind='duplicate' AND reason='sameHardcoverBook' AND book_id=2 AND other_book_id=1") != 1 {
		t.Fatal("missing or repeated question")
	}
	if _, ok, err := f.svc.loadRow(t.Context(), 1); ok || err != nil {
		t.Fatal("later link would sync", err)
	}
	if _, ok, err := f.svc.loadRow(t.Context(), 2); !ok || err != nil {
		t.Fatal("primary link skipped", err)
	}
	if _, err := f.svc.SetMatch(t.Context(), 1, 101); err != nil {
		t.Fatal(err)
	}
	if count(t, f.st, "SELECT count(*) FROM review_items WHERE reason='sameHardcoverBook'") != 0 {
		t.Fatal("obsolete question survived relink")
	}
	if _, err := f.svc.SetMatch(t.Context(), 1, 100); err != nil {
		t.Fatal(err)
	}
	execSQL(t, f.st, "DELETE FROM books WHERE id=2")
	if _, ok, err := f.svc.loadRow(t.Context(), 1); !ok || err != nil {
		t.Fatal("no promotion", err)
	}
}
