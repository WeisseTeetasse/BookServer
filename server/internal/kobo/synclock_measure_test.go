//go:build measure

// A measurement, not a test: it prints numbers and checks nothing about
// them, so it is left out of every test run unless asked for by its tag.

package kobo

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"bookserver/internal/store"
)

// How long a library sync keeps other writers out, and how much of that is
// finding the books of the smart shelves:
//
//	go test -tags measure ./internal/kobo -run TestMeasureSyncLock -v
func TestMeasureSyncLock(t *testing.T) {
	for _, size := range []struct{ books, smart int }{{420, 5}, {420, 20}, {2000, 5}, {2000, 20}} {
		t.Run(fmt.Sprintf("books=%d,smart=%d", size.books, size.smart), func(t *testing.T) { measureSyncLock(t, size.books, size.smart) })
	}
}

func measureSyncLock(t *testing.T, books, smart int) {
	e := newEnv(t)
	statuses := []string{"want", "reading", "read", "dnf"}
	tx, err := e.st.W.Begin()
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		if _, err := tx.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= books; i++ {
		now := time.Now().UTC().Add(-time.Duration(i) * time.Hour)
		exec(`INSERT INTO authors (id, name, sort_name) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, i/3+1, fmt.Sprint("Writer ", i/3), fmt.Sprint("Writer ", i/3))
		exec(`INSERT INTO books (id, uuid, title, sort_title, description, language, added_at, updated_at) VALUES (?, ?, ?, ?, ?, 'en', ?, ?)`,
			i, uuid.NewString(), fmt.Sprint("Forest Journey ", i), fmt.Sprint("Forest Journey ", i), fmt.Sprint("A walk with stones and waves, part ", i), now, now)
		exec(`INSERT INTO book_authors (book_id, author_id) VALUES (?, ?)`, i, i/3+1)
		exec(`INSERT INTO reading_states (book_id, status, rating, updated_at) VALUES (?, ?, ?, ?)`, i, statuses[i%4], float64(i%5+1), now)
		exec(`INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES (?, 'kepub', ?, 1000, ?, ?)`, i, fmt.Sprint("books/", i), fmt.Sprint("sha", i), now)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var shelves []int64
	for i := range smart {
		f := []store.ShelfFilter{{Status: "read"}, {Q: "Journey 1"}, {MinRating: 4}, {Q: "waves", Status: "want"}, {AddedWithinDays: 30}}[i%5]
		id, err := e.st.CreateShelf(e.ctx, store.ShelfInput{Name: fmt.Sprint("Smart ", i), Filter: &f}, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		shelves = append(shelves, id)
	}
	dev := e.device("Measured")

	// sync runs one answer while another writer keeps asking for its turn;
	// wait is the longest it was kept out.
	tok := syncToken{}
	sync := func() (took, wait time.Duration, more bool) {
		stop, done := make(chan struct{}), make(chan time.Duration)
		go func() {
			var longest time.Duration
			for {
				select {
				case <-stop:
					done <- longest
					return
				default:
				}
				t0 := time.Now()
				if tx, err := e.st.W.BeginTx(e.ctx, nil); err == nil {
					longest = max(longest, time.Since(t0))
					tx.Rollback()
				}
				time.Sleep(200 * time.Microsecond)
			}
		}()
		time.Sleep(2 * time.Millisecond)
		t0 := time.Now()
		_, receipt, more, err := e.svc.librarySync(e.ctx, dev, "http://x", tok)
		took = time.Since(t0)
		close(stop)
		wait = <-done
		if err != nil {
			t.Fatal(err)
		}
		tok = syncToken{ours: true, Receipt: &receipt}
		return took, wait, more
	}
	var first time.Duration
	answers := 0
	for more := true; more; answers++ {
		var wait time.Duration
		_, wait, more = sync()
		first = max(first, wait)
	}
	var took, wait, member []time.Duration
	for range 30 {
		a, b, more := sync()
		if more {
			t.Fatal("the device should have every book by now")
		}
		took, wait = append(took, a), append(wait, b)
		t0 := time.Now()
		for _, id := range shelves {
			if _, err := e.st.ShelfBookIDs(e.ctx, id); err != nil {
				t.Fatal(err)
			}
		}
		member = append(member, time.Since(t0))
	}
	show := func(d []time.Duration) string {
		slices.Sort(d)
		return fmt.Sprintf("median %.1f ms, slowest %.1f ms", d[len(d)/2].Seconds()*1000, d[len(d)-1].Seconds()*1000)
	}
	t.Logf("first sync, %d answers: another writer waited at most %.1f ms", answers, first.Seconds()*1000)
	t.Logf("later sync: whole %s; another writer waited %s; smart shelves' books %s", show(took), show(wait), show(member))
}
