package hardcover

// Timing of the duplicate list at the real library's size (PERF-01). The
// fixture is the external review's (pass 2): n linked books, "Forest
// Journey 1..n" by "Writer 1..n/2"; with missingEven every even book is
// not on the shelves, so the duplicate list searches a twin for each.
//
//	go test ./internal/hardcover -run '^$' -bench Duplicates -benchmem

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"bookserver/internal/events"
	"bookserver/internal/jobs"
	"bookserver/internal/store/storetest"
)

func dupPerfFixture(tb testing.TB, n int, missingEven bool) *Service {
	tb.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, filepath.Join(tb.TempDir(), "p.db"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { st.Close() })
	svc := New(st, NewClient("http://127.0.0.1:1"), jobs.NewManager(st, 1, nil), events.NewBroker())
	set := DefaultSyncSettings()
	set.Enabled = true
	if _, err := svc.SetSyncSettings(ctx, set); err != nil {
		tb.Fatal(err)
	}
	now := time.Now().UTC()
	tx, err := st.W.Begin()
	if err != nil {
		tb.Fatal(err)
	}
	exec := func(q string, args ...any) {
		if _, err := tx.Exec(q, args...); err != nil {
			tb.Fatal(err)
		}
	}
	for i := 1; i <= n; i++ {
		title := fmt.Sprintf("Forest Journey %d", i)
		author := fmt.Sprintf(`["Writer %d"]`, (i+1)/2)
		exec(`INSERT INTO books (id, uuid, title, sort_title, hardcover_id, added_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			i, fmt.Sprintf("u%d", i), title, title, 10000+i, now, now)
		exec(`INSERT INTO hc_books (id, title, authors, fetched_at) VALUES (?, ?, ?, ?)`, 10000+i, title, author, now)
		if !missingEven || i%2 == 1 {
			exec(`INSERT INTO hc_user_books (hc_book_id, user_book_id, status, fetched_at) VALUES (?, ?, 'want', ?)`, 10000+i, 50000+i, now)
		}
	}
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
	return svc
}

func BenchmarkDuplicates(b *testing.B) {
	ctx := context.Background()
	for _, n := range []int{420, 1000} {
		b.Run(fmt.Sprintf("books=%d", n), func(b *testing.B) {
			svc := dupPerfFixture(b, n, true)
			if _, err := svc.Duplicates(ctx); err != nil { // fills the shelf cache, as in a running server
				b.Fatal(err)
			}
			b.ResetTimer()
			for range b.N {
				if _, err := svc.Duplicates(ctx); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
