package api

import (
	"context"
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/epub/epubtest"
)

// The contract test checks the form of the answers. This one checks that the
// reading calls answer with what is really there: an endpoint that returns
// nothing, or ignores a filter, is wrong although its answer has the right form.
func TestAPIAnswersWhatIsThere(t *testing.T) {
	env := newAPIEnv(t)
	ctx := context.Background()

	book := func(title, author, series, extra string, shade uint8) []byte {
		return epubtest.Make(epubtest.Book{
			Title: title, Authors: []string{author}, Language: "en", Series: series, SeriesIndex: "1",
			Cover: epubtest.JPEG(300, 450, color.RGBA{shade, 60, 120, 255}), Extra: extra,
		})
	}
	if j := env.uploadBooks(map[string][]byte{
		"a.epub": book("The Lighthouse", "Ada Example", "Coast", "The keeper counted the waves.", 10),
		"b.epub": book("Harbour Lights", "Ben Sample", "Harbour", "The harbour master slept.", 20),
		"c.epub": book("Night Garden", "Ben Sample", "", "Moths, and far away the waves.", 30),
	}); j.Status != Done {
		t.Fatalf("import: %+v", j)
	}
	ids := map[string]int64{}
	authors := map[string]int64{}
	series := map[string]int64{}
	var all BookPage
	env.must(200, "GET", "/api/books", nil, &all)
	for _, b := range all.Items {
		ids[b.Title] = b.Id
		for _, a := range b.Authors {
			authors[a.Name] = a.Id
		}
		if b.Series != nil {
			series[b.Series.Name] = b.Series.Id
		}
	}
	a, b, c := ids["The Lighthouse"], ids["Harbour Lights"], ids["Night Garden"]
	env.must(200, "PATCH", fmt.Sprintf("/api/books/%d/reading", a), map[string]any{"status": "reading"}, nil)
	env.must(200, "PATCH", fmt.Sprintf("/api/books/%d/reading", b), map[string]any{"status": "read"}, nil)
	env.must(200, "PATCH", fmt.Sprintf("/api/books/%d/reading", c), map[string]any{"status": "dnf"}, nil)

	titles := func(query string) string {
		t.Helper()
		var p BookPage
		env.must(200, "GET", "/api/books?sort=title&order=asc"+query, nil, &p)
		var got []string
		for _, it := range p.Items {
			got = append(got, it.Title)
		}
		if p.Total != len(got) {
			t.Errorf("books%s: total %d, %d listed", query, p.Total, len(got))
		}
		return strings.Join(got, ", ")
	}
	for query, want := range map[string]string{
		"":                "Harbour Lights, The Lighthouse, Night Garden", // "The" does not count
		"&q=harbour":      "Harbour Lights",
		"&status=reading": "The Lighthouse",
		"&status=want":    "",
		"&authorId=" + fmt.Sprint(authors["Ben Sample"]): "Harbour Lights, Night Garden",
		"&seriesId=" + fmt.Sprint(series["Coast"]):       "The Lighthouse",
	} {
		if got := titles(query); got != want {
			t.Errorf("books%s: %q, want %q", query, got, want)
		}
	}

	counts := func(query string) string {
		t.Helper()
		var n LibraryCounts
		env.must(200, "GET", "/api/library/counts"+query, nil, &n)
		return fmt.Sprintf("total %d want %d reading %d read %d dnf %d",
			n.Total, n.Status.Want, n.Status.Reading, n.Status.Read, n.Status.Dnf)
	}
	if got, want := counts(""), "total 3 want 0 reading 1 read 1 dnf 1"; got != want {
		t.Errorf("counts: %s, want %s", got, want)
	}
	// The same filters as the list above, so the numbers fit the books shown.
	for query, want := range map[string]string{
		"?q=harbour": "total 1 want 0 reading 0 read 1 dnf 0",
		"?authorId=" + fmt.Sprint(authors["Ben Sample"]): "total 2 want 0 reading 0 read 1 dnf 1",
		"?seriesId=" + fmt.Sprint(series["Coast"]):       "total 1 want 0 reading 1 read 0 dnf 0",
	} {
		if got := counts(query); got != want {
			t.Errorf("counts%s: %s, want %s", query, got, want)
		}
	}

	var now struct{ Items []CurrentRead }
	env.must(200, "GET", "/api/home/reading", nil, &now)
	if len(now.Items) != 1 || now.Items[0].Book.Id != a {
		t.Errorf("now reading: %+v, want The Lighthouse alone", now.Items)
	}

	// Half an hour with a book today, and Harbour Lights read today.
	at := time.Now().UTC()
	if _, err := env.st.W.ExecContext(ctx, `INSERT INTO reading_log (source, at, book_id, minutes) VALUES ('library', ?, ?, 30)`, at, a); err != nil {
		t.Fatal(err)
	}
	var st ReadingStats
	env.must(200, "GET", "/api/home/stats?days=30", nil, &st)
	month := at.In(time.Local).Format("2006-01")
	minutes := map[string]int{}
	for _, m := range st.MinutesPerMonth {
		minutes[m.Month] = m.Minutes
	}
	finished := map[string]int{}
	for _, m := range st.BooksPerMonth {
		finished[m.Month] = m.Books
	}
	if minutes[month] != 30 || st.YearMinutes != 30 {
		t.Errorf("minutes in %s: %d (year %d), want 30: %+v", month, minutes[month], st.YearMinutes, st.MinutesPerMonth)
	}
	if finished[month] != 1 || st.YearBooks != 1 {
		t.Errorf("books finished in %s: %d (year %d), want 1: %+v", month, finished[month], st.YearBooks, st.BooksPerMonth)
	}

	for _, id := range []int64{a, b, c} {
		env.waitFor("the text index", func() bool {
			ok, err := env.srv.Content.Indexed(ctx, id)
			return err == nil && ok
		})
	}
	var found TextSearchResult
	env.must(200, "GET", "/api/search/text?q=waves", nil, &found)
	var in []int64
	for _, it := range found.Items {
		in = append(in, it.Book.Id)
		if len(it.Snippets) == 0 || it.Chapters == 0 {
			t.Errorf("%s: found without a place in the book: %+v", it.Book.Title, it)
		}
	}
	slices.Sort(in)
	if want := []int64{min(a, c), max(a, c)}; found.Total != 2 || !slices.Equal(in, want) {
		t.Errorf("books with %q inside: total %d, %v, want 2, %v", "waves", found.Total, in, want)
	}

	// What the two-way sync did is listed, newest first.
	for i, field := range []string{"rating", "status"} {
		if _, err := env.st.W.ExecContext(ctx, `INSERT INTO hc_sync_log (at, book_id, hc_book_id, title, field, direction, old_value, new_value, outcome, message)
			VALUES (?, ?, 501, 'The Lighthouse', ?, 'toHardcover', 'old', 'new', 'done', '')`, at.Add(time.Duration(i)*time.Second), a, field); err != nil {
			t.Fatal(err)
		}
	}
	var log struct{ Items []HardcoverSyncLogEntry }
	env.must(200, "GET", "/api/hardcover/sync/log", nil, &log)
	var got []string
	for _, e := range log.Items {
		if e.Change.BookId != a || e.Change.Title != "The Lighthouse" {
			t.Errorf("sync log entry: %+v", e)
		}
		got = append(got, string(e.Change.Field))
	}
	if !slices.Equal(got, []string{"status", "rating"}) {
		t.Errorf("sync log: %v, want [status rating]", got)
	}
}
