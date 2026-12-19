package importer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bookserver/internal/epub/epubtest"
	"bookserver/internal/store/dbq"
)

// wantBooks checks how many books the library has: rows, EPUB rows and
// EPUB files on disk.
func (e *env) wantBooks(t *testing.T, want int) {
	t.Helper()
	var books, files int
	if err := e.st.R.QueryRow(`SELECT (SELECT COUNT(*) FROM books), (SELECT COUNT(*) FROM book_files)`).Scan(&books, &files); err != nil {
		t.Fatal(err)
	}
	onDisk, err := filepath.Glob(filepath.Join(e.paths.Books, "*", "*.epub"))
	if err != nil {
		t.Fatal(err)
	}
	if books != want || files != want || len(onDisk) != want {
		t.Fatalf("library has %d books, %d file rows, %d files on disk; want %d of each", books, files, len(onDisk), want)
	}
}

// The same file in two uploads, both staged before either import ran: the
// first import adds the book, the second reports a duplicate (BS-13).
func TestSameFileInTwoWaitingUploads(t *testing.T) {
	e := setup(t)
	data := dune("twice")
	b1 := e.stage(t, "", upload{"one.epub", data})
	b2 := e.stage(t, "", upload{"two.epub", data})

	r1, j1 := e.runJob(t, b1)
	if len(r1.Imported) != 1 || len(r1.Duplicates) != 0 || len(r1.Failed) != 0 {
		t.Fatalf("first upload: %+v", r1)
	}
	if j1.Message != "1 imported" {
		t.Errorf("first job's message: %q", j1.Message)
	}
	id := r1.Imported[0].BookID

	r2, j2 := e.runJob(t, b2)
	if len(r2.Imported) != 0 || len(r2.Duplicates) != 1 || len(r2.Failed) != 0 {
		t.Fatalf("second upload: %+v", r2)
	}
	if want := (Duplicate{File: "two.epub", BookID: id, Reason: ReasonSameFile}); r2.Duplicates[0] != want {
		t.Errorf("second upload's duplicate: %+v, want %+v", r2.Duplicates[0], want)
	}
	if j2.Message != "0 imported, 1 already in the library" {
		t.Errorf("second job's message: %q", j2.Message)
	}
	e.wantBooks(t, 1)
	if evs := e.libraryEvents(); len(evs) != 1 || evs[0].action != "added" || len(evs[0].ids) != 1 || evs[0].ids[0] != id {
		t.Errorf("library events: %+v", evs)
	}
}

// An import interrupted after it added a book, then resumed at the next
// start, still reports that book as imported. Another upload of the same
// file, staged and waiting at the same time, reports a duplicate.
func TestResumedImportKeepsItsSuccess(t *testing.T) {
	e := newEnv(t) // not started yet: the jobs below wait
	ctx := context.Background()
	data := dune("resumed")
	other := epubtest.Make(epubtest.Book{Title: "Other", Authors: []string{"A B"}})
	b1 := e.stage(t, "", upload{"one.epub", data}, upload{"other.epub", other})
	b2 := e.stage(t, "", upload{"two.epub", data})

	// The first run got as far as its first file when the server stopped:
	// the book is there, the job is still marked running.
	before := &Result{}
	if _, err := e.im.importOne(ctx, b1, b1.Files[0], before); err != nil || len(before.Imported) != 1 {
		t.Fatalf("first run: %v %+v", err, before)
	}
	queue := func(b Batch) int64 {
		params, err := json.Marshal(b.JobParams())
		if err != nil {
			t.Fatal(err)
		}
		j, err := e.st.WQ.CreateJob(ctx, dbq.CreateJobParams{Kind: KindImport, Params: string(params), CreatedAt: time.Now().UTC()})
		if err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	id1, id2 := queue(b1), queue(b2)
	if _, err := e.st.W.Exec(`UPDATE jobs SET status = 'running' WHERE id = ?`, id1); err != nil {
		t.Fatal(err)
	}
	e.start(t)

	r1, j1 := e.waitJob(t, id1)
	if len(r1.Imported) != 2 || len(r1.Duplicates) != 0 || len(r1.Failed) != 0 {
		t.Fatalf("resumed import: %+v", r1)
	}
	if r1.Imported[0] != before.Imported[0] {
		t.Errorf("resumed import reports %+v, the first run had %+v", r1.Imported[0], before.Imported[0])
	}
	if j1.Message != "2 imported" {
		t.Errorf("resumed job's message: %q", j1.Message)
	}
	r2, _ := e.waitJob(t, id2)
	if len(r2.Imported) != 0 || len(r2.Duplicates) != 1 || r2.Duplicates[0].BookID != before.Imported[0].BookID {
		t.Fatalf("other upload: %+v", r2)
	}
	e.wantBooks(t, 2)
}

// The server died after filing the book but before the database had it: the
// next run imports it normally and leaves no second copy behind.
func TestResumedImportReusesFiledBook(t *testing.T) {
	e := setup(t)
	b := e.stage(t, "", upload{"Dune.epub", dune("half")})
	dst := filepath.Join(e.paths.Books, b.bookUUID(b.Files[0]), "Dune.epub")
	if err := placeFile(e.im.incomingPath(b, b.Files[0]), dst); err != nil {
		t.Fatal(err)
	}
	if r := e.run(t, b); len(r.Imported) != 1 || len(r.Failed) != 0 {
		t.Fatalf("result: %+v", r)
	}
	e.wantBooks(t, 1)
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != string(dune("half")) {
		t.Fatalf("stored file differs from the upload (%d bytes, %v)", len(got), err)
	}
}

// Two uploads with the same file name but different content are two books.
func TestSameNameDifferentFilesInTwoUploads(t *testing.T) {
	e := setup(t)
	book := func(title string) []byte {
		return epubtest.Make(epubtest.Book{Title: title, Authors: []string{"A B"}})
	}
	b1 := e.stage(t, "", upload{"book.epub", book("One")})
	b2 := e.stage(t, "", upload{"book.epub", book("Two")})
	r1, r2 := e.run(t, b1), e.run(t, b2)
	for i, r := range []Result{r1, r2} {
		if len(r.Imported) != 1 || len(r.Duplicates) != 0 || len(r.Failed) != 0 {
			t.Fatalf("upload %d: %+v", i+1, r)
		}
	}
	if r1.Imported[0].BookID == r2.Imported[0].BookID {
		t.Fatal("both uploads report the same book")
	}
	e.wantBooks(t, 2)
}
