package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"image/color"
	"mime/multipart"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/jobs"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

type env struct {
	im    *Importer
	jm    *jobs.Manager
	st    *store.Store
	paths config.Paths

	mu    sync.Mutex
	added []int64
}

func setup(t *testing.T) *env {
	t.Helper()
	paths := config.NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &env{st: st, paths: paths}
	e.im = &Importer{Store: st, Paths: paths, Library: func(action string, ids []int64) {
		e.mu.Lock()
		e.added = append(e.added, ids...)
		e.mu.Unlock()
	}}
	e.jm = jobs.NewManager(st, 2, nil)
	e.jm.Register(KindImport, e.im.ImportKind())
	e.jm.Register(KindThumbnails, e.im.ThumbnailsKind())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.jm.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return e
}

type upload struct {
	name string
	data []byte
}

// importFiles stages the files as an upload would and runs the job to the end.
func (e *env) importFiles(t *testing.T, dup string, files ...upload) Result {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, f := range files {
		w, _ := mw.CreateFormFile("files", f.name)
		w.Write(f.data)
	}
	mw.Close()
	p, err := e.im.Stage(context.Background(), multipart.NewReader(&body, mw.Boundary()), dup)
	if err != nil {
		t.Fatal(err)
	}
	return e.run(t, p)
}

func (e *env) run(t *testing.T, p Batch) Result {
	t.Helper()
	j, err := e.jm.Enqueue(context.Background(), KindImport, JobTitle(p), p.JobParams())
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		j, _ = e.st.RQ.GetJob(context.Background(), j.ID)
		if j.Status == "done" || j.Status == "failed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if j.Status != "done" {
		t.Fatalf("job %s: %v", j.Status, j.Error)
	}
	var r Result
	if err := json.Unmarshal([]byte(j.Result.String), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func dune(extra string) []byte {
	return epubtest.Make(epubtest.Book{
		Title: "Dune", Authors: []string{"Frank Herbert"}, Series: "Dune", SeriesIndex: "1",
		ISBN: "9780441172719", Description: "Spice.\n\nWorms.", Language: "en", Date: "1965",
		Subjects: []string{"Science Fiction"}, Cover: epubtest.JPEG(600, 900, color.RGBA{190, 120, 40, 255}),
		Extra: extra,
	})
}

func TestImportBook(t *testing.T) {
	e := setup(t)
	r := e.importFiles(t, "", upload{"Dune.epub", dune("a")}, upload{"notes.txt", []byte("hi")}, upload{"broken.epub", []byte("PK\x03\x04junk")})
	if len(r.Imported) != 1 || len(r.Failed) != 2 || len(r.Duplicates) != 0 {
		t.Fatalf("result: %+v", r)
	}
	id := r.Imported[0].BookID
	b, err := e.st.RQ.GetBook(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if b.Title != "Dune" || b.SortTitle != "Dune" || b.SeriesName.String != "Dune" || b.SeriesIndex.Float64 != 1 ||
		b.Isbn.String != "9780441172719" || b.PublishedDate.String != "1965" || b.CoverVersion != 1 {
		t.Fatalf("book: %+v", b)
	}
	if b.Description.String != "<p>Spice.</p><p>Worms.</p>" {
		t.Fatalf("description: %q", b.Description.String)
	}
	if !b.CoverColor.Valid || b.CoverColor.String[0] != '#' {
		t.Fatalf("cover color: %+v", b.CoverColor)
	}
	for _, size := range []string{"full", "thumb"} {
		if _, err := os.Stat(e.paths.CoverPath(b.Uuid, size)); err != nil {
			t.Fatalf("%s cover: %v", size, err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(e.paths.Books, b.Uuid, "*.epub"))
	if len(files) != 1 || filepath.Base(files[0]) != "Dune.epub" {
		t.Fatalf("book file: %v", files)
	}
	if left, _ := os.ReadDir(e.paths.Incoming); len(left) != 0 {
		t.Fatalf("incoming not emptied: %d files", len(left))
	}
	authors, _ := e.st.RQ.AuthorsForBooks(context.Background(), []int64{id})
	if len(authors) != 1 || authors[0].Name != "Frank Herbert" {
		t.Fatalf("authors: %+v", authors)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.added) != 1 || e.added[0] != id {
		t.Fatalf("library events: %v", e.added)
	}
}

func TestDuplicates(t *testing.T) {
	e := setup(t)
	first := e.importFiles(t, "", upload{"Dune.epub", dune("a")})
	id := first.Imported[0].BookID

	// Same file, same ISBN, same title and author.
	other := epubtest.Make(epubtest.Book{Title: "dune", Authors: []string{"frank herbert"}, Extra: "b"})
	r := e.importFiles(t, "", upload{"again.epub", dune("a")}, upload{"isbn.epub", dune("b")}, upload{"title.epub", other})
	if len(r.Imported) != 0 || len(r.Duplicates) != 3 {
		t.Fatalf("result: %+v", r)
	}
	want := []string{ReasonSameFile, ReasonSameISBN, ReasonSameTitleAuthor}
	for i, d := range r.Duplicates {
		if d.BookID != id || d.Reason != want[i] {
			t.Fatalf("duplicate %d: %+v", i, d)
		}
	}

	// The same new file twice in one upload: one book, one duplicate.
	twin := epubtest.Make(epubtest.Book{Title: "Twin", Authors: []string{"A B"}})
	r = e.importFiles(t, "", upload{"twin.epub", twin}, upload{"twin copy.epub", twin})
	if len(r.Imported) != 1 || len(r.Duplicates) != 1 || r.Duplicates[0].BookID != r.Imported[0].BookID {
		t.Fatalf("twins: %+v", r)
	}

	// duplicates=add imports another edition, but never the same file twice.
	r = e.importFiles(t, DuplicatesAdd, upload{"again.epub", dune("a")}, upload{"isbn.epub", dune("b")})
	if len(r.Imported) != 1 || len(r.Duplicates) != 1 || r.Duplicates[0].Reason != ReasonSameFile {
		t.Fatalf("add mode: %+v", r)
	}
}

// A job that is run again (after a restart) reports what an earlier run
// already imported as imported, not as duplicates.
func TestRerunIsIdempotent(t *testing.T) {
	e := setup(t)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	w, _ := mw.CreateFormFile("files", "Dune.epub")
	w.Write(dune("a"))
	mw.Close()
	p, err := e.im.Stage(context.Background(), multipart.NewReader(&body, mw.Boundary()), "")
	if err != nil {
		t.Fatal(err)
	}
	// As if a run stopped right after importing the file.
	first := &Result{}
	if _, err := e.im.importOne(context.Background(), p, p.Files[0], first); err != nil || len(first.Imported) != 1 {
		t.Fatalf("first run: %v %+v", err, first)
	}
	second := e.run(t, p)
	if len(second.Imported) != 1 || second.Imported[0].BookID != first.Imported[0].BookID || len(second.Duplicates) != 0 {
		t.Fatalf("rerun: %+v", second)
	}
	if _, err := os.Stat(e.im.batchDir(p.ID)); !os.IsNotExist(err) {
		t.Fatal("batch folder kept after the import")
	}
}

func TestStageRejectsEmptyUpload(t *testing.T) {
	e := setup(t)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.WriteField("other", "x")
	mw.Close()
	if _, err := e.im.Stage(context.Background(), multipart.NewReader(&body, mw.Boundary()), ""); err != ErrNoFiles {
		t.Fatalf("err = %v", err)
	}
}

func TestSweep(t *testing.T) {
	e := setup(t)
	old := filepath.Join(e.paths.Incoming, "old")
	fresh := filepath.Join(e.paths.Incoming, "fresh")
	queued := filepath.Join(e.paths.Incoming, "queued")
	for _, d := range []string{old, fresh, queued} {
		os.MkdirAll(d, 0o755)
	}
	past := time.Now().Add(-48 * time.Hour)
	os.Chtimes(old, past, past)
	os.Chtimes(queued, past, past)
	// A queued job's batch is kept however old it is. (Written straight to
	// the table, so no worker picks it up.)
	if _, err := e.st.WQ.CreateJob(context.Background(), dbq.CreateJobParams{
		Kind: KindImport, Params: `{"batch":"queued"}`, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.im.Sweep(context.Background(), 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old staged file kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("fresh staged file removed")
	}
	if _, err := os.Stat(queued); err != nil {
		t.Fatal("batch of a queued job removed")
	}
}

func TestThumbnailsJob(t *testing.T) {
	e := setup(t)
	r := e.importFiles(t, "", upload{"Dune.epub", dune("a")})
	j, err := e.jm.Enqueue(context.Background(), KindThumbnails, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if j, _ = e.st.RQ.GetJob(context.Background(), j.ID); j.Status == "done" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	b, _ := e.st.RQ.GetBook(context.Background(), r.Imported[0].BookID)
	if j.Status != "done" || b.CoverVersion != 2 {
		t.Fatalf("job %s, cover version %d", j.Status, b.CoverVersion)
	}
}

func TestSortNames(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"The Hobbit", "en"}: "Hobbit, The", {"A", "en"}: "A", {"Der Process", "de-AT"}: "Process, Der",
		{"Die Hard", "en"}: "Die Hard", {"L'Étranger", "fr"}: "Étranger, L'",
	} {
		if got := SortTitle(in[0], in[1]); got != want {
			t.Errorf("SortTitle(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"Ursula K. Le Guin": "Le Guin, Ursula K.", "Frank Herbert": "Herbert, Frank", "Plato": "Plato",
		"Ludwig van Beethoven": "van Beethoven, Ludwig", "Herbert, Frank": "Herbert, Frank",
		"Martin Luther King Jr.": "King Jr., Martin Luther",
	} {
		if got := AuthorSort(in); got != want {
			t.Errorf("AuthorSort(%q) = %q, want %q", in, got, want)
		}
	}
}
