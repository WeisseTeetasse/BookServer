package importer

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"bookserver/internal/epub"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/store"
)

// fileName makes a safe, readable file name: reserved characters become
// "-", control characters go, dots and spaces at the ends are trimmed,
// at most 80 characters, never empty.
func TestFileNameIsSafe(t *testing.T) {
	long := strings.Repeat("é", 100)
	exact := map[string]string{
		"Dune":                 "Dune",
		"AC/DC: Live?":         "AC-DC- Live-",
		`a\b*c"d<e>f|g`:        "a-b-c-d-e-f-g",
		"  ..Hidden title.. ":  "Hidden title",
		"Too    many   spaces": "Too many spaces",
		"Bell\x07and\x1bEsc":   "BellandEsc",
		"":                     "book",
		"...":                  "book",
		" . . ":                "book",
		"\x00\x01":             "book",
		long:                   strings.Repeat("é", 80),
	}
	for in, want := range exact {
		if got := fileName(in); got != want {
			t.Errorf("fileName(%q) = %q, want %q", in, got, want)
		}
	}
	// Properties for hostile titles: the name stays one plain path element.
	for _, in := range []string{"../../etc/passwd", `..\..\Windows`, "..", "/", "a/../../b", "x\ny\tz", "COM1: <>|?*", long + "/x"} {
		got := fileName(in)
		if got == "" || got == "." || got == ".." || strings.ContainsAny(got, `/\:*?"<>|`) {
			t.Errorf("fileName(%q) = %q is not a safe name", in, got)
		}
		if strings.IndexFunc(got, unicode.IsControl) >= 0 {
			t.Errorf("fileName(%q) = %q keeps control characters", in, got)
		}
		if strings.HasPrefix(got, ".") || strings.HasSuffix(got, ".") || strings.HasPrefix(got, " ") || strings.HasSuffix(got, " ") {
			t.Errorf("fileName(%q) = %q starts or ends with a dot or space", in, got)
		}
		if utf8.RuneCountInString(got) > 80 {
			t.Errorf("fileName(%q) is %d characters", in, utf8.RuneCountInString(got))
		}
		rel := filepath.Join("books", "u", got+".epub")
		if filepath.Dir(rel) != filepath.Join("books", "u") {
			t.Errorf("fileName(%q) = %q leaves books/<uuid>/: %s", in, got, rel)
		}
	}
}

// A book with a hostile title is still filed as books/<uuid>/<safe name>.epub.
func TestStoredPathStaysInBookFolder(t *testing.T) {
	e := setup(t)
	data := epubtest.Make(epubtest.Book{Title: "../../Evil/Title: Part 1?", Authors: []string{"Some Writer"}})
	r := e.importFiles(t, "", upload{"evil.epub", data})
	if len(r.Imported) != 1 {
		t.Fatalf("result %+v", r)
	}
	ctx := context.Background()
	b, _ := e.st.RQ.GetBook(ctx, r.Imported[0].BookID)
	f, err := e.st.RQ.EpubFileOf(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.IsAbs(f.Path) || filepath.Dir(f.Path) != filepath.Join("books", b.Uuid) || filepath.Ext(f.Path) != ".epub" {
		t.Fatalf("stored path %q", f.Path)
	}
	if _, err := os.Stat(filepath.Join(e.paths.Root, f.Path)); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(e.paths.Books)
	if len(entries) != 1 || entries[0].Name() != b.Uuid {
		t.Fatalf("books/ holds %v", entries)
	}
	if b.Title != "../../Evil/Title: Part 1?" {
		t.Fatalf("title changed: %q", b.Title)
	}
}

// EPUB subjects never become tags (Hardcover provides genres).
func TestNoTagsFromSubjects(t *testing.T) {
	e := setup(t)
	data := epubtest.Make(epubtest.Book{Title: "Tagged", Authors: []string{"Some Writer"},
		Subjects: []string{"Science Fiction", "Fiction / General", "Space opera"}})
	r := e.importFiles(t, "", upload{"tagged.epub", data})
	if len(r.Imported) != 1 {
		t.Fatalf("result %+v", r)
	}
	var tags, bookTags int
	e.st.R.QueryRow(`SELECT COUNT(*) FROM tags`).Scan(&tags)
	e.st.R.QueryRow(`SELECT COUNT(*) FROM book_tags`).Scan(&bookTags)
	if tags != 0 || bookTags != 0 {
		t.Fatalf("tags %d, book_tags %d", tags, bookTags)
	}
	if got, _ := e.st.RQ.TagsForBook(context.Background(), r.Imported[0].BookID); len(got) != 0 {
		t.Fatalf("book tags %v", got)
	}
}

// Metadata is tidied: whitespace collapsed, blank titles from the file name,
// "unknown" and empty authors dropped.
func TestCleanMetadata(t *testing.T) {
	md := cleanMetadata(epub.Metadata{
		Title: "  The   Long\tWay \n Home ",
		Authors: []epub.Author{
			{Name: "  Frank   Herbert "}, {Name: "Unknown"}, {Name: "   "}, {Name: "UNKNOWN"}, {Name: "Brian\tHerbert", FileAs: "Herbert, Brian"},
		},
	}, "ignored.epub")
	if md.Title != "The Long Way Home" {
		t.Errorf("title %q", md.Title)
	}
	var names []string
	for _, a := range md.Authors {
		names = append(names, a.Name)
	}
	if !slices.Equal(names, []string{"Frank Herbert", "Brian Herbert"}) || md.Authors[1].FileAs != "Herbert, Brian" {
		t.Errorf("authors %+v", md.Authors)
	}
	for upload, want := range map[string]string{
		"My Book.kepub.epub": "My Book",
		"My Book.EPUB":       "My Book",
		"Other.kepub":        "Other",
	} {
		if got := cleanMetadata(epub.Metadata{Title: " \t "}, upload).Title; got != want {
			t.Errorf("blank title from %q = %q, want %q", upload, got, want)
		}
	}
}

// bookName strips book extensions; JobTitle names one file or counts several.
func TestJobTitles(t *testing.T) {
	for in, want := range map[string]string{
		"X.kepub.epub": "X", "Y.EPUB": "Y", "Z.kepub": "Z", " Spaced .epub": "Spaced", "notes.txt": "notes.txt", "A.b.epub": "A.b",
	} {
		if got := bookName(in); got != want {
			t.Errorf("bookName(%q) = %q, want %q", in, got, want)
		}
	}
	one := Batch{Files: []StagedFile{{Name: "Dune.kepub.epub"}}}
	if got := JobTitle(one); got != "Importing Dune" {
		t.Errorf("one file: %q", got)
	}
	rej := Batch{Rejected: []Failure{{File: "notes.txt"}}}
	if got := JobTitle(rej); got != "Importing notes.txt" {
		t.Errorf("one rejected: %q", got)
	}
	three := Batch{ID: "b1", Duplicates: DuplicatesAdd, Files: []StagedFile{{Name: "a.epub"}, {Name: "b.epub"}}, Rejected: []Failure{{File: "c.txt"}}}
	if got := JobTitle(three); got != "Importing 3 books" {
		t.Errorf("three: %q", got)
	}
	if p := three.JobParams(); p != (JobParams{Batch: "b1", Files: 3, Duplicates: DuplicatesAdd}) {
		t.Errorf("job params %+v", p)
	}
}

// The job's final message sums up the outcome.
func TestSummary(t *testing.T) {
	r := &Result{
		Imported:   []Imported{{BookID: 1}, {BookID: 2, ReviewItemID: 9}},
		Duplicates: []Duplicate{{BookID: 3}},
		Failed:     []Failure{{File: "x"}},
	}
	if got := summary(r); got != "2 imported, 1 already in the library, 1 to review, 1 failed" {
		t.Errorf("summary %q", got)
	}
	if got := summary(&Result{}); got != "0 imported" {
		t.Errorf("empty summary %q", got)
	}
	for reason, want := range map[string]string{
		ReasonSameFile: "the same file", ReasonSameISBN: "the same ISBN", ReasonSameTitleAuthor: "the same title and author",
	} {
		if got := reasonText(reason); got != want {
			t.Errorf("reasonText(%s) = %q", reason, got)
		}
	}
}

// DeleteBook removes the book's rows (reading state, shelves, review items),
// files and covers, and authors and series no other book uses.
func TestDeleteBookPrunes(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	first := e.importFiles(t, "", upload{"Dune.epub", dune("a")}).Imported[0].BookID
	second := e.importFiles(t, "", upload{"Messiah.epub", epubtest.Make(epubtest.Book{
		Title: "Dune Messiah", Authors: []string{"Frank Herbert", "Co Writer"}})}).Imported[0].BookID
	b1, _ := e.st.RQ.GetBook(ctx, first)

	if err := e.st.UpdateReadingState(ctx, first, store.ReadingUpdate{Progress: ptr(0.5)}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	shelf, err := e.st.CreateShelf(ctx, store.ShelfInput{Name: "Desert", BookIDs: []int64{first, second}}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	libBefore := len(e.libraryEvents())

	if err := e.im.DeleteBook(ctx, first); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.RQ.GetBook(ctx, first); err == nil {
		t.Fatal("book still there")
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := e.st.R.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM reading_states WHERE book_id = ?`, first); n != 0 {
		t.Fatal("reading state kept")
	}
	if ids, _ := e.st.ShelfBookIDs(ctx, shelf); !slices.Equal(ids, []int64{second}) {
		t.Fatalf("shelf books %v", ids)
	}
	if n := count(`SELECT COUNT(*) FROM series WHERE name = 'Dune'`); n != 0 {
		t.Fatal("unused series kept")
	}
	if n := count(`SELECT COUNT(*) FROM authors WHERE name = 'Frank Herbert'`); n != 1 {
		t.Fatal("author still used by another book was pruned")
	}
	for _, dir := range []string{filepath.Join(e.paths.Books, b1.Uuid), filepath.Join(e.paths.Covers, b1.Uuid)} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("%s kept", dir)
		}
	}
	ev := e.libraryEvents()[libBefore:]
	if len(ev) != 1 || ev[0].action != "removed" || !slices.Equal(ev[0].ids, []int64{first}) {
		t.Fatalf("library events %+v", ev)
	}

	if err := e.im.DeleteBook(ctx, second); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT COUNT(*) FROM authors`); n != 0 {
		t.Fatalf("%d authors left without books", n)
	}
	if err := e.im.DeleteBook(ctx, 999); err == nil {
		t.Fatal("deleting a missing book succeeded")
	}
}

func ptr[T any](v T) *T { return &v }
