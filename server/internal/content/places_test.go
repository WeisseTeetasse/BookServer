package content

// The places a search gives for its passages: which chapter of the KEPUB and
// which match there, so that the web reader can open one.

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/epub"
	"bookserver/internal/kepub"
)

// Each passage is numbered by the match it was cut around.
func TestSnippetsMatchNumbers(t *testing.T) {
	// "sea" at matches 0 and 1 (one passage), 2 alone, then "sea ship" as 3 and 4.
	text := "sea " + fill(1, 3) + " sea " + fill(4, 60) + " sea " + fill(64, 60) + " sea ship"
	for _, c := range []struct {
		name, q string
		inOrder bool
		max     int
		want    []int
	}{
		{"in order: the first match of each passage", "sea ", true, 10, []int{0, 2, 3}},
		{"the best one first: it has both words", "sea ship ", false, 1, []int{3}},
		{"in order, only passages with both words", "sea ship ", true, 10, []int{3}},
		{"the first best one when all are equal", "sea ", false, 1, []int{0}},
	} {
		found, _ := ParseQuery(c.q).snippetsIn(text, c.max, c.inOrder)
		var got []int
		for _, f := range found {
			got = append(got, f.match)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: matches %v, want %v", c.name, got, c.want)
		}
	}
}

// A passage names a place only in a book with a KEPUB: its chapter file and
// the match's number there, in the global search and in the book's own.
func TestSearchGivesPlaces(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	far := strings.Repeat("and on it went ", 20)
	book := func(title string) []byte {
		return bookEPUB(title,
			chapter{"One", "The lantern hung there. " + far + "A second lantern swung."},
			chapter{"Two", "No lantern here but this."})
	}
	h.addBook(t, 1, "Readable", book("Readable"))
	h.addBook(t, 2, "Unconverted", book("Unconverted"))
	if _, err := h.st.W.Exec(`INSERT INTO book_files (book_id, format, path, size, sha256, created_at)
		VALUES (1, 'kepub', 'books/uuid-Readable/x.kepub.epub', 1, 'x', ?)`, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.enqueueStale(ctx, []int64{1, 2}); err != nil {
		t.Fatal(err)
	}
	h.runJobs(t, 1)

	source := filepath.Join(h.paths.Root, "books", "uuid-Readable", "Readable.epub")
	b, err := epub.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	one, two := b.Spine()[0], b.Spine()[1]
	places := func(ss []Snippet) []string {
		var out []string
		for _, s := range ss {
			out = append(out, s.File+" #"+strings.Repeat("|", s.Match))
		}
		return out
	}

	ss, _, err := h.svc.SearchBook(ctx, 1, "lantern", 10)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := places(ss), []string{one + " #", one + " #|", two + " #"}; !slices.Equal(got, want) {
		t.Errorf("book search: %v, want %v", got, want)
	}
	ss, _, err = h.svc.SearchBook(ctx, 2, "lantern", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 3 || ss[0].File != "" || ss[2].File != "" {
		t.Errorf("a book without a KEPUB: %v", places(ss))
	}

	found, _, err := h.svc.Search(ctx, "second lantern", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64][]string{}
	for _, f := range found {
		got[f.BookID] = places(f.Snippets)
	}
	// Both words are in chapter one only; "second lantern" is its match 1
	// ("lantern" being match 0).
	if want := []string{one + " #|"}; !slices.Equal(got[1], want) {
		t.Errorf("global search: %v, want %v", got[1], want)
	}
	if want := []string{" #"}; !slices.Equal(got[2], want) {
		t.Errorf("global search, no KEPUB: %v, want %v", got[2], want)
	}
}

// The index reads the EPUB and the reader the KEPUB, so a match number means
// the same words only when both read alike. Checked word for word on real
// books when BOOKSERVER_SAMPLE_EPUBS names a folder of them.
func TestSampleBooksReadAlikeAsKEPUB(t *testing.T) {
	dir := os.Getenv("BOOKSERVER_SAMPLE_EPUBS")
	if dir == "" {
		t.Skip("BOOKSERVER_SAMPLE_EPUBS not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.epub"))
	if len(files) == 0 {
		t.Fatalf("no books in %s", dir)
	}
	norms := func(text string) []string {
		var out []string
		for _, w := range words(text) {
			out = append(out, w.norm)
		}
		return out
	}
	chapters, differ := 0, 0
	for _, f := range files {
		tmp := t.TempDir()
		dst := filepath.Join(tmp, "b.kepub.epub")
		if _, err := kepub.Convert(context.Background(), f, dst, tmp, kepub.Metadata{Title: "T"}); err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
			continue
		}
		plain, err := epub.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		kobo, err := epub.Open(dst)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range plain.Pages() {
			e, ok := kobo.Entry(p.Href)
			if !ok {
				t.Errorf("%s: the KEPUB has no %s", filepath.Base(f), p.Href)
				continue
			}
			rc, err := e.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				t.Fatal(err)
			}
			text, _ := epub.SpanText(data)
			chapters++
			if a, b := norms(p.Text), norms(text); !slices.Equal(a, b) {
				differ++
				at := 0
				for at < len(a) && at < len(b) && a[at] == b[at] {
					at++
				}
				t.Errorf("%s: %s reads %d words as EPUB, %d as KEPUB, first difference at word %d",
					filepath.Base(f), p.Href, len(a), len(b), at)
			}
		}
		plain.Close()
		kobo.Close()
	}
	t.Logf("%d books, %d chapters, %d differ", len(files), chapters, differ)
}
