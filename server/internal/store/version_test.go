package store_test

import (
	"context"
	"path/filepath"
	"testing"

	"bookserver/internal/store"
	"bookserver/internal/store/storetest"
)

// Version changes with every write and with nothing else.
func TestVersion(t *testing.T) {
	st, err := storetest.Open(t.Context(), filepath.Join(t.TempDir(), "v.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	version := func(ctx context.Context) store.Version {
		t.Helper()
		v, err := st.Version(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	first := version(t.Context())
	var n int
	if err := st.R.QueryRow("SELECT count(*) FROM books").Scan(&n); err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if version(gone) != first || version(t.Context()) != first {
		t.Error("another version although nothing was written")
	}
	for range 2 {
		if _, err := st.W.Exec("INSERT INTO listened_books (hc_book_id, listened, updated_at) VALUES ((SELECT count(*) + 1 FROM listened_books), 1, 0)"); err != nil {
			t.Fatal(err)
		}
		next := version(t.Context())
		if next == first {
			t.Error("the same version after a write")
		}
		first = next
	}
}
