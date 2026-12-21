package highlights

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"bookserver/internal/store/storetest"
)

func widgetSetup(t *testing.T) (*Service, time.Time) {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	loc := time.FixedZone("test", 3600)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, loc)
	old := now.AddDate(-1, 0, 0).UTC()
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	must(`INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES
		(1, 'u1', 'One', 'One', ?, ?), (2, 'u2', 'Two', 'Two', ?, ?)`, old, old, old, old)
	must(`INSERT INTO reading_states (book_id, status, updated_at) VALUES (2, 'reading', ?)`, old)
	add := func(id, book int64, kind, text string, starred bool, created time.Time, deleted bool) {
		var del any
		if deleted {
			del = created
		}
		must(`INSERT INTO annotations (id, kobo_id, book_id, kind, text, starred, kobo_json, kobo_modified_at, created_at, updated_at, deleted_at)
			VALUES (?, ?, ?, ?, ?, ?, '{}', ?, ?, ?, ?)`, id, "k"+string(rune('a'+id)), book, kind, text, starred, created, created, created, del)
	}
	thisYear := now.AddDate(0, -1, 0).UTC()
	add(1, 1, "highlight", "old one", false, old, false)
	add(2, 1, "highlight", "this year one", false, thisYear, false)
	add(3, 1, "note", "this year two", true, thisYear.Add(time.Hour), false)
	add(4, 2, "highlight", "reading book", false, thisYear.Add(2*time.Hour), false)
	add(5, 2, "bookmark", "", false, thisYear.Add(3*time.Hour), false)
	add(6, 2, "highlight", "deleted", false, thisYear.Add(4*time.Hour), true)
	return &Service{Store: st, Now: func() time.Time { return now }, Loc: loc}, now
}

func TestWidgetModes(t *testing.T) {
	s, _ := widgetSetup(t)
	ctx := context.Background()

	w, err := s.Widget(ctx, WidgetQuery{Mode: "latest", Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if w.Pool != 4 || len(w.Items) != 3 || w.Items[0].ID != 4 || w.Items[2].ID != 2 {
		t.Fatalf("latest: pool %d, %+v", w.Pool, ids(w.Items))
	}

	w, _ = s.Widget(ctx, WidgetQuery{Mode: "reading"})
	if w.Pool != 1 || len(w.Items) != 1 || w.Items[0].ID != 4 {
		t.Fatalf("reading: pool %d, %v", w.Pool, ids(w.Items))
	}

	w, _ = s.Widget(ctx, WidgetQuery{Mode: "stats"})
	st := w.Stats
	if st == nil || st.Year != 2026 || st.ThisYear != 3 || st.AllTime != 4 || st.Starred != 1 || st.BooksThisYear != 2 {
		t.Fatalf("stats: %+v", st)
	}
	if st.TopBook == nil || st.TopBook.BookID != 1 || st.TopBook.Count != 2 {
		t.Fatalf("top book: %+v", st.TopBook)
	}

	a, _ := s.Widget(ctx, WidgetQuery{})
	b, _ := s.Widget(ctx, WidgetQuery{Mode: "quote"})
	if a.Mode != "quote" || len(a.Items) != 1 || a.Items[0].ID != b.Items[0].ID || a.Pool != 4 {
		t.Fatalf("quote not stable: %v %v", ids(a.Items), ids(b.Items))
	}
	for range 20 {
		c, _ := s.Widget(ctx, WidgetQuery{Mode: "quote", Shuffle: true, Exclude: a.Items[0].ID})
		if len(c.Items) != 1 || c.Items[0].ID == a.Items[0].ID {
			t.Fatalf("shuffle returned the excluded one")
		}
	}
}

func TestQuoteChangesByDayAndFavoursStarred(t *testing.T) {
	pool := []candidate{}
	for i := int64(1); i <= 10; i++ {
		pool = append(pool, candidate{id: i, starred: i == 1})
	}
	wins, days := 0, 2000
	seen := map[int64]bool{}
	d := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range days {
		id := pickWeighted(pool, d.AddDate(0, 0, i).Format(time.DateOnly))
		seen[id] = true
		if id == 1 {
			wins++
		}
	}
	// starred: 4 / (4 + 9) of the days, about 31 %; unstarred about 8 % each
	if f := float64(wins) / float64(days); f < 0.25 || f > 0.37 {
		t.Fatalf("starred won %.2f of days", f)
	}
	if len(seen) != 10 {
		t.Fatalf("only %d different quotes", len(seen))
	}
}

func TestWidgetEmpty(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Service{Store: st}
	for _, m := range []string{"quote", "latest", "reading", "stats"} {
		w, err := s.Widget(ctx, WidgetQuery{Mode: m, Shuffle: m == "quote"})
		if err != nil || w.Pool != 0 || len(w.Items) != 0 {
			t.Fatalf("%s: %v %+v", m, err, w)
		}
	}
}

func ids(hs []Highlight) []int64 {
	out := []int64{}
	for _, h := range hs {
		out = append(out, h.ID)
	}
	return out
}
