package importer

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"image/color"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/jobs"
	"bookserver/internal/review"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
	"bookserver/internal/store/storetest"
)

type env struct {
	im    *Importer
	rq    *review.Queue
	jm    *jobs.Manager
	st    *store.Store
	paths config.Paths

	mu      sync.Mutex
	added   []int64
	library []event // every Library call
	reviews []event // every review event
}

// event is one notification: an action and the ids it names.
type event struct {
	action string
	ids    []int64
}

func (e *env) libraryEvents() []event {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]event(nil), e.library...)
}

func (e *env) reviewEvents() []event {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]event(nil), e.reviews...)
}

// setup is newEnv with the job manager running, so enqueued imports run.
func setup(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.start(t)
	return e
}

// start runs the job manager until the test ends.
func (e *env) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.jm.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

// newEnv builds the importer, review queue and job manager without starting
// the manager's workers: jobs written to the table stay queued.
func newEnv(t *testing.T) *env {
	t.Helper()
	paths := config.NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := storetest.Open(context.Background(), paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &env{st: st, paths: paths}
	e.im = &Importer{Store: st, Paths: paths, Library: func(action string, ids []int64) {
		e.mu.Lock()
		e.added = append(e.added, ids...)
		e.library = append(e.library, event{action, append([]int64(nil), ids...)})
		e.mu.Unlock()
	}}
	e.rq = &review.Queue{Store: st, Notify: func(action string, ids []int64) {
		e.mu.Lock()
		e.reviews = append(e.reviews, event{action, append([]int64(nil), ids...)})
		e.mu.Unlock()
	}}
	e.im.Review = e.rq
	e.rq.Register(KindDuplicate, e.im.DuplicateKind())
	e.jm = jobs.NewManager(st, 2, nil)
	e.jm.Register(KindImport, e.im.ImportKind())
	e.jm.Register(KindThumbnails, e.im.ThumbnailsKind())
	return e
}

type upload struct {
	name string
	data []byte
}

// importFiles stages the files and runs the job to the end.
func (e *env) importFiles(t *testing.T, dup string, files ...upload) Result {
	t.Helper()
	return e.run(t, e.stage(t, dup, files...))
}

func (e *env) run(t *testing.T, p Batch) Result {
	t.Helper()
	r, _ := e.runJob(t, p)
	return r
}

// runJob queues the batch's import job, waits for it and returns its result
// and the finished job.
func (e *env) runJob(t *testing.T, p Batch) (Result, dbq.Job) {
	t.Helper()
	j, err := e.jm.Enqueue(context.Background(), KindImport, JobTitle(p), p.JobParams())
	if err != nil {
		t.Fatal(err)
	}
	return e.waitJob(t, j.ID)
}

// waitIncomingEmpty waits for the batch folders to go: they are removed
// just after the job is saved as done.
func (e *env) waitIncomingEmpty(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		left, _ := os.ReadDir(e.paths.Incoming)
		if len(left) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("incoming not emptied after the import: %d entries", len(left))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitJob waits for an import job to finish.
func (e *env) waitJob(t *testing.T, id int64) (Result, dbq.Job) {
	t.Helper()
	var j dbq.Job
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		j, _ = e.st.RQ.GetJob(context.Background(), id)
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
	return r, j
}

// duneCover is made once: drawing it pixel by pixel is slow under -race.
var duneCover = sync.OnceValue(func() []byte { return epubtest.JPEG(600, 900, color.RGBA{190, 120, 40, 255}) })

func dune(extra string) []byte {
	return epubtest.Make(epubtest.Book{
		Title: "Dune", Authors: []string{"Frank Herbert"}, Series: "Dune", SeriesIndex: "1",
		ISBN: "9780441172719", Description: "Spice.\n\nWorms.", Language: "en", Date: "1965",
		Subjects: []string{"Science Fiction"}, Cover: duneCover(),
		Extra: extra,
	})
}

// An EPUB is imported with its metadata, cover, thumbnail and file; bad parts fail.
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
	e.waitIncomingEmpty(t)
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

// Identical files are skipped; same ISBN or title+first author are imported and queued for review.
func TestDuplicates(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	first := e.importFiles(t, "", upload{"Dune.epub", dune("a")})
	id := first.Imported[0].BookID

	// The same file is skipped; the same ISBN, or title and author, is
	// imported and queued for review.
	other := epubtest.Make(epubtest.Book{Title: "dune", Authors: []string{"frank herbert"}, Extra: "b"})
	r := e.importFiles(t, "", upload{"again.epub", dune("a")}, upload{"isbn.epub", dune("b")}, upload{"title.epub", other})
	if len(r.Imported) != 2 || len(r.Duplicates) != 1 || r.Duplicates[0].Reason != ReasonSameFile || r.Duplicates[0].BookID != id {
		t.Fatalf("result: %+v", r)
	}
	want := []string{ReasonSameISBN, ReasonSameTitleAuthor}
	for i, imp := range r.Imported {
		if imp.DuplicateOf != id || imp.Reason != want[i] || imp.ReviewItemID == 0 {
			t.Fatalf("imported %d: %+v", i, imp)
		}
	}
	items, _ := e.st.RQ.ListReviewItems(ctx, 10)
	if len(items) != 2 || items[0].Kind != KindDuplicate || items[0].OtherBookID.Int64 != id {
		t.Fatalf("review items: %+v", items)
	}
	for i, it := range items {
		if it.BookID != r.Imported[i].BookID || it.Reason != want[i] || it.ID != r.Imported[i].ReviewItemID {
			t.Fatalf("review item %d: %+v, imported %+v", i, it, r.Imported[i])
		}
	}
	// The skipped identical file added no book: the first book plus two.
	var nBooks int
	if err := e.st.R.QueryRow(`SELECT COUNT(*) FROM books`).Scan(&nBooks); err != nil || nBooks != 3 {
		t.Fatalf("books after duplicates: %d %v", nBooks, err)
	}
	// Each queued item was announced with a review "added" event.
	announced := map[int64]bool{}
	for _, ev := range e.reviewEvents() {
		if ev.action == "added" {
			for _, id := range ev.ids {
				announced[id] = true
			}
		}
	}
	if !announced[items[0].ID] || !announced[items[1].ID] {
		t.Fatalf("review events %+v, items %d and %d", e.reviewEvents(), items[0].ID, items[1].ID)
	}

	// The same new file twice in one upload: one book, one duplicate.
	twin := epubtest.Make(epubtest.Book{Title: "Twin", Authors: []string{"A B"}})
	r = e.importFiles(t, "", upload{"twin.epub", twin}, upload{"twin copy.epub", twin})
	if len(r.Imported) != 1 || len(r.Duplicates) != 1 || r.Duplicates[0].BookID != r.Imported[0].BookID {
		t.Fatalf("twins: %+v", r)
	}

	// duplicates=add imports without queueing.
	r = e.importFiles(t, DuplicatesAdd, upload{"third.epub", dune("c")})
	if len(r.Imported) != 1 || r.Imported[0].ReviewItemID != 0 || r.Imported[0].DuplicateOf != 0 {
		t.Fatalf("add mode: %+v", r)
	}
	if items, _ := e.st.RQ.ListReviewItems(ctx, 10); len(items) != 2 {
		t.Fatalf("add mode queued a review item: %+v", items)
	}
}

// An ISBN printed inside the book is used when the metadata has none.
func TestPrintedISBNFallback(t *testing.T) {
	e := setup(t)
	data := epubtest.Make(epubtest.Book{
		Title: "No Metadata ISBN", Authors: []string{"A. Writer"}, Language: "en",
		Extra: "Copyright page. ISBN 978-0-441-17271-9 (ebook)",
	})
	r := e.importFiles(t, "", upload{"plain.epub", data})
	if len(r.Imported) != 1 {
		t.Fatalf("result: %+v", r)
	}
	b, err := e.st.RQ.GetBook(context.Background(), r.Imported[0].BookID)
	if err != nil {
		t.Fatal(err)
	}
	if b.Isbn.String != "9780441172719" {
		t.Fatalf("isbn: %q", b.Isbn.String)
	}
}

// A .kepub upload is accepted and stored as the book's EPUB.
func TestKepubUpload(t *testing.T) {
	e := setup(t)
	k := e.importFiles(t, "", upload{"Dune.kepub", dune("kobo")})
	if len(k.Imported) != 1 {
		t.Fatalf("kepub: %+v", k)
	}
	f, _ := e.st.RQ.EpubFileOf(context.Background(), k.Imported[0].BookID)
	if filepath.Ext(f.Path) != ".epub" {
		t.Fatalf("stored as %s", f.Path)
	}
}

// keepBoth, keepOld and replaceOld do what their names say to books, files, covers and items.
func TestResolveDuplicate(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	old := e.importFiles(t, "", upload{"Dune.epub", dune("a")}).Imported[0].BookID
	oldBook, _ := e.st.RQ.GetBook(ctx, old)

	// keepBoth: both stay, the item goes.
	n := e.importFiles(t, "", upload{"b.epub", dune("b")}).Imported[0]
	if _, err := e.rq.Resolve(ctx, n.ReviewItemID, "nonsense", nil); !errors.Is(err, review.ErrBadAction) {
		t.Fatalf("bad action: %v", err)
	}
	if _, err := e.rq.Resolve(ctx, n.ReviewItemID, ActionKeepBoth, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.RQ.GetBook(ctx, n.BookID); err != nil {
		t.Fatal("keepBoth removed a book")
	}
	if _, err := e.st.RQ.GetReviewItem(ctx, n.ReviewItemID); err == nil {
		t.Fatal("keepBoth left the review item")
	}
	if b, _ := e.st.RQ.GetBook(ctx, old); b.Uuid != oldBook.Uuid {
		t.Fatal("keepBoth changed the old book")
	}

	// keepOld: the new book and its files go.
	n = e.importFiles(t, "", upload{"c.epub", dune("c")}).Imported[0]
	nb, _ := e.st.RQ.GetBook(ctx, n.BookID)
	kept, err := e.rq.Resolve(ctx, n.ReviewItemID, ActionKeepOld, nil)
	if err != nil || kept != old {
		t.Fatalf("keepOld: %v %d", err, kept)
	}
	if _, err := e.st.RQ.GetBook(ctx, n.BookID); err == nil {
		t.Fatal("keepOld kept the new book")
	}
	if _, err := os.Stat(filepath.Join(e.paths.Books, nb.Uuid)); !os.IsNotExist(err) {
		t.Fatal("keepOld left the new book's files")
	}
	if _, err := os.Stat(filepath.Join(e.paths.Covers, nb.Uuid)); !os.IsNotExist(err) {
		t.Fatal("keepOld left the new book's covers")
	}
	if _, err := e.st.RQ.GetBook(ctx, old); err != nil {
		t.Fatal("keepOld removed the old book")
	}

	// replaceOld: the old book gets the new file, the new book goes.
	n = e.importFiles(t, "", upload{"d.epub", dune("d")}).Imported[0]
	newBook, _ := e.st.RQ.GetBook(ctx, n.BookID)
	newFile, _ := e.st.RQ.EpubFileOf(ctx, n.BookID)
	prevFile, _ := e.st.RQ.EpubFileOf(ctx, old)
	// The old book has a KEPUB made from its previous file: it goes stale.
	kepubRel := filepath.Join("books", oldBook.Uuid, "Dune.kepub.epub")
	if err := os.WriteFile(filepath.Join(e.paths.Root, kepubRel), []byte("old kepub"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.W.Exec(`INSERT INTO book_files (book_id, format, path, size, sha256, created_at)
		VALUES (?, 'kepub', ?, 9, 'x', ?)`, old, kepubRel, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	libBefore := len(e.libraryEvents())
	if _, err := e.rq.Resolve(ctx, n.ReviewItemID, ActionReplaceOld, nil); err != nil {
		t.Fatal(err)
	}
	got, err := e.st.RQ.EpubFileOf(ctx, old)
	if err != nil || got.Sha256 != newFile.Sha256 {
		t.Fatalf("old book's file: %+v %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(e.paths.Root, got.Path)); err != nil {
		t.Fatalf("moved file missing: %v", err)
	}
	if prevFile.Path != got.Path {
		if _, err := os.Stat(filepath.Join(e.paths.Root, prevFile.Path)); !os.IsNotExist(err) {
			t.Fatal("previous file kept")
		}
	}
	if b, _ := e.st.RQ.GetBook(ctx, old); b.Uuid != oldBook.Uuid || b.CoverVersion <= oldBook.CoverVersion {
		t.Fatalf("old book changed: %+v", b)
	}
	if _, err := e.st.RQ.GetBook(ctx, n.BookID); err == nil {
		t.Fatal("replaceOld kept the new book")
	}
	for _, dir := range []string{filepath.Join(e.paths.Books, newBook.Uuid), filepath.Join(e.paths.Covers, newBook.Uuid)} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("replaceOld left %s", dir)
		}
	}
	if _, err := os.Stat(e.paths.CoverPath(oldBook.Uuid, "full")); err != nil {
		t.Fatalf("replaceOld lost the old book's cover: %v", err)
	}
	e.noStagedCovers(t)
	var kepubs int
	e.st.R.QueryRow(`SELECT COUNT(*) FROM book_files WHERE book_id = ? AND format = 'kepub'`, old).Scan(&kepubs)
	if kepubs != 0 {
		t.Fatal("replaceOld kept the stale KEPUB row")
	}
	if _, err := os.Stat(filepath.Join(e.paths.Root, kepubRel)); !os.IsNotExist(err) {
		t.Fatal("replaceOld kept the stale KEPUB file")
	}
	// The library hears that the new book went and the old one changed.
	var removed, updated bool
	for _, ev := range e.libraryEvents()[libBefore:] {
		removed = removed || (ev.action == "removed" && len(ev.ids) == 1 && ev.ids[0] == n.BookID)
		updated = updated || (ev.action == "updated" && len(ev.ids) == 1 && ev.ids[0] == old)
	}
	if !removed || !updated {
		t.Fatalf("library events after replaceOld: %+v", e.libraryEvents()[libBefore:])
	}
	if items, _ := e.st.RQ.ListReviewItems(ctx, 10); len(items) != 0 {
		t.Fatalf("items left: %+v", items)
	}
	// Authors still used by the old book survive the pruning.
	if a, _ := e.st.RQ.AuthorsForBooks(ctx, []int64{old}); len(a) != 1 {
		t.Fatalf("authors: %+v", a)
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
	e.waitIncomingEmpty(t)
}

// An upload without "files" parts is refused and leaves nothing in incoming/.
func TestStageRejectsEmptyUpload(t *testing.T) {
	e := newEnv(t)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.WriteField("other", "x")
	mw.Close()
	if _, err := e.im.Stage(context.Background(), multipart.NewReader(&body, mw.Boundary()), ""); err != ErrNoFiles {
		t.Fatalf("err = %v", err)
	}
	if left, _ := os.ReadDir(e.paths.Incoming); len(left) != 0 {
		t.Fatalf("incoming not empty after a refused upload: %d entries", len(left))
	}
}

// Sweep removes old batch folders but keeps fresh ones and those of queued jobs.
func TestSweep(t *testing.T) {
	e := newEnv(t) // no workers: the job below must stay queued
	old := filepath.Join(e.paths.Incoming, "old")
	fresh := filepath.Join(e.paths.Incoming, "fresh")
	queued := filepath.Join(e.paths.Incoming, "queued")
	running := filepath.Join(e.paths.Incoming, "running")
	finished := filepath.Join(e.paths.Incoming, "finished")
	for _, d := range []string{old, fresh, queued, running, finished} {
		os.MkdirAll(d, 0o755)
	}
	past := time.Now().Add(-48 * time.Hour)
	for _, d := range []string{old, queued, running, finished} {
		os.Chtimes(d, past, past)
	}
	// A running job's batch is kept too; a finished job's is not.
	for _, j := range []struct{ batch, status string }{{"running", "running"}, {"finished", "done"}} {
		if _, err := e.st.W.Exec(`INSERT INTO jobs (kind, status, params, created_at) VALUES (?, ?, ?, ?)`,
			KindImport, j.status, `{"batch":"`+j.batch+`"}`, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	// A queued job's batch is kept however old it is. (Written straight to
	// the table; newEnv starts no worker, so it stays queued.)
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
	if _, err := os.Stat(running); err != nil {
		t.Fatal("batch of a running job removed")
	}
	if _, err := os.Stat(finished); !os.IsNotExist(err) {
		t.Fatal("old batch of a finished job kept")
	}
}

// The thumbnails job rebuilds every thumbnail and bumps cover_version.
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

// SortTitle moves leading articles per language; AuthorSort gives "Last, First".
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

// An EPUB whose package document kepubify cannot read (here: no OPF name
// space, never closed) is refused, since it could never reach the Kobo; a
// good book in the same upload is still imported.
func TestRefusesEPUBThatCannotBeConverted(t *testing.T) {
	e := setup(t)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, body string) {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	add("mimetype", "application/epub+zip")
	add("META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="c.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	add("c.opf", `<package><metadata><dc:title>x`)
	zw.Close()

	r := e.importFiles(t, "", upload{"broken.epub", buf.Bytes()}, upload{"Dune.epub", dune("")})
	if len(r.Imported) != 1 || r.Imported[0].File != "Dune.epub" {
		t.Fatalf("imported: %+v", r.Imported)
	}
	if len(r.Failed) != 1 || r.Failed[0].File != "broken.epub" || !strings.Contains(r.Failed[0].Error, "can't be converted for the Kobo") {
		t.Fatalf("failed: %+v", r.Failed)
	}
	var n int
	e.st.R.QueryRow("SELECT count(*) FROM books").Scan(&n)
	if n != 1 {
		t.Fatalf("%d books in the library", n)
	}
}

func TestEditionNormalization(t *testing.T) {
	for _, s := range []string{"Fool’s Quest (Fitz and the Fool, Book 2)", "The Fool's Quest: subtitle", "FOOL’S QUEST [Volume 2]"} {
		if editionTitle(s) != editionTitle("Fool's Quest") {
			t.Error(s)
		}
	}
	if editionTitle("FF3 Assassin’s Fate") == editionTitle("Assassin's Fate") {
		t.Fatal("stripped series code")
	}
	if editionAuthor("Hobb, Robin") != editionAuthor("Robin Hobb") || editionAuthor("Hobb Robin") != editionAuthor("Róbin Hobb") {
		t.Fatal("author order")
	}
}

func TestEditionScanAndDecision(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	add := func(title, author string) Imported {
		return e.importFiles(t, "", upload{"book.epub", epubtest.Make(epubtest.Book{Title: title, Authors: []string{author}})}).Imported[0]
	}
	a := add("Fool's Quest", "Hobb, Robin")
	b := add("Fool’s Quest (Fitz and the Fool, Book 2)", "Robin Hobb")
	if b.ReviewItemID == 0 {
		t.Fatal("no duplicate review")
	}
	if _, err := e.rq.Resolve(ctx, b.ReviewItemID, ActionKeepBoth, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if n, err := e.im.scanEditions(ctx); err != nil || n != 0 {
			t.Fatal("asked again", n, err)
		}
	}
	c := add("Other", "Other Author")
	if _, err := e.st.W.Exec("UPDATE books SET hardcover_id=88 WHERE id IN (?,?)", a.BookID, c.BookID); err != nil {
		t.Fatal(err)
	}
	if n, err := e.im.scanEditions(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := e.im.scanEditions(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := e.st.W.Exec("INSERT INTO reading_states(book_id,status,progress,updated_at) VALUES(?,'reading',0.42,current_timestamp)", c.BookID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateShelf(ctx, store.ShelfInput{Name: "Travel", BookIDs: []int64{c.BookID}}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := e.st.R.QueryRow("SELECT id FROM review_items WHERE kind='duplicate' AND book_id=?", c.BookID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.rq.Resolve(ctx, id, ActionKeepOld, nil); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.st.R.QueryRow("SELECT count(*) FROM shelf_books JOIN reading_states USING(book_id) WHERE book_id=? AND progress=0.42 AND NOT EXISTS(SELECT 1 FROM hc_removals)", a.BookID).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

// Seen on a real library: "Battle Mage" and "Battle Mage: Aquila" (books 1
// and 2 of a series), and "Exodus: The Archimedes Engine" / "Exodus: The
// Helium Sea" (two Hardcover books) are not editions of each other.
func TestEditionOtherVolumes(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	add := func(b epubtest.Book) Imported {
		b.Authors = []string{"Peter Flannery"}
		return e.importFiles(t, "", upload{"book.epub", epubtest.Make(b)}).Imported[0]
	}
	one := add(epubtest.Book{Title: "Battle Mage", Series: "The Souls of Wrath", SeriesIndex: "1"})
	two := add(epubtest.Book{Title: "Battle Mage: Aquila", Series: "The Souls of Wrath", SeriesIndex: "2"})
	if two.ReviewItemID != 0 {
		t.Fatal("book 2 of the series asked as an edition of book 1")
	}
	again := add(epubtest.Book{Title: "Battle Mage (The Souls of Wrath, Book 1)", Series: "The Souls of Wrath", SeriesIndex: "1"})
	if again.ReviewItemID == 0 || again.DuplicateOf != one.BookID {
		t.Fatalf("another edition of book 1 not asked: %+v", again)
	}
	if _, err := e.rq.Resolve(ctx, again.ReviewItemID, ActionKeepBoth, nil); err != nil {
		t.Fatal(err)
	}

	// Without series numbers, different Hardcover links tell them apart.
	a := add(epubtest.Book{Title: "Exodus: The Archimedes Engine"})
	b := add(epubtest.Book{Title: "Exodus: The Helium Sea", Extra: "b"})
	if b.ReviewItemID == 0 {
		t.Fatal("expected the import to ask (nothing tells them apart yet)")
	}
	if _, err := e.rq.Resolve(ctx, b.ReviewItemID, ActionKeepBoth, nil); err != nil {
		t.Fatal(err)
	}
	// Forget that decision, as if the pair had never been asked, and link
	// the two books to different Hardcover books.
	if _, err := e.st.W.Exec("DELETE FROM edition_pairs WHERE newer=?", b.BookID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.W.Exec("UPDATE books SET hardcover_id=CASE id WHEN ? THEN 501 ELSE 502 END WHERE id IN (?,?)", a.BookID, a.BookID, b.BookID); err != nil {
		t.Fatal(err)
	}
	if n, err := e.im.scanEditions(ctx); err != nil || n != 0 {
		t.Fatalf("scan asked %d time(s) about different Hardcover books or series numbers: %v", n, err)
	}
}

// "Keep the new edition" on a book that already shows Hardcover's details
// keeps a fresh snapshot of the new file whose author list is a JSON array,
// the shape the Hardcover details job reads (it failed on a string, HC-240).
func TestReplaceOldSnapshotAuthorsArray(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	old := e.importFiles(t, "", upload{"Dune.epub", dune("a")}).Imported[0].BookID
	if _, err := e.st.W.Exec(`INSERT INTO book_metadata (book_id, source, hc_book_id, file_values, applied_at)
		VALUES (?, 'hardcover', 5, '{"title":"Dune","authors":["Frank Herbert"],"hadCover":true}', ?)`, old, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	n := e.importFiles(t, "", upload{"Dune2.epub", dune("b")}).Imported[0]
	if n.ReviewItemID == 0 {
		t.Fatalf("no review item: %+v", n)
	}
	if _, err := e.rq.Resolve(ctx, n.ReviewItemID, ActionReplaceOld, nil); err != nil {
		t.Fatal(err)
	}
	var raw string
	var hc *int64
	if err := e.st.R.QueryRow(`SELECT file_values, hc_book_id FROM book_metadata WHERE book_id = ?`, old).Scan(&raw, &hc); err != nil {
		t.Fatal(err)
	}
	var fv struct {
		Title       string   `json:"title"`
		Authors     []string `json:"authors"`
		Series      string   `json:"series"`
		SeriesIndex *float64 `json:"seriesIndex"`
		HadCover    bool     `json:"hadCover"`
	}
	if err := json.Unmarshal([]byte(raw), &fv); err != nil {
		t.Fatalf("snapshot does not decode: %v\n%s", err, raw)
	}
	if fv.Title != "Dune" || len(fv.Authors) != 1 || fv.Authors[0] != "Frank Herbert" || fv.Series != "Dune" ||
		fv.SeriesIndex == nil || *fv.SeriesIndex != 1 || !fv.HadCover {
		t.Fatalf("snapshot: %+v\n%s", fv, raw)
	}
	if hc != nil {
		t.Fatalf("hc_book_id kept: %d (the details job must apply again)", *hc)
	}
}

// Details set by hand stay on the book when another edition's file takes its
// place; the stored file details are the new file's, never the edits. Edits
// made on the new copy count when the old one has none.
func TestReplaceOldKeepsEdits(t *testing.T) {
	ctx := context.Background()
	for name, onOld := range map[string]bool{"edits on the old copy": true, "edits only on the new copy": false} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			old := e.importFiles(t, "", upload{"Dune.epub", dune("a")}).Imported[0].BookID
			n := e.importFiles(t, "", upload{"Dune2.epub", dune("b")}).Imported[0]
			if n.ReviewItemID == 0 {
				t.Fatalf("no review item: %+v", n)
			}
			var fileISBN sql.NullString
			if err := e.st.R.QueryRow(`SELECT isbn FROM books WHERE id = ?`, n.BookID).Scan(&fileISBN); err != nil {
				t.Fatal(err)
			}
			// As internal/hardcover/edits.go leaves an edited book.
			edited := func(id int64, title string) {
				for _, q := range []string{
					`INSERT INTO book_metadata (book_id, source, file_values, cover_url, applied_at)
						SELECT id, 'hardcover', json_object('title', title, 'authors', json('[]'), 'isbn', coalesce(isbn, '')), 'https://x', '2026-12-22' FROM books WHERE id = ?1`,
					`INSERT INTO book_edits (book_id, edits, updated_at) VALUES (?1, json_object('title', ?2, 'isbn', '9780547773742'), '2026-12-22')`,
					`UPDATE books SET title = ?2, isbn = '9780547773742' WHERE id = ?1`,
				} {
					if _, err := e.st.W.Exec(q, id, title); err != nil {
						t.Fatal(err)
					}
				}
			}
			want := "New copy"
			edited(n.BookID, want)
			if onOld {
				want = "Old copy"
				edited(old, want)
			}
			if _, err := e.rq.Resolve(ctx, n.ReviewItemID, ActionReplaceOld, nil); err != nil {
				t.Fatal(err)
			}
			var title string
			var isbn sql.NullString
			if err := e.st.R.QueryRow(`SELECT json_extract(e.edits, '$.title'), b.isbn FROM book_edits e JOIN books b ON b.id = e.book_id WHERE e.book_id = ?`, old).Scan(&title, &isbn); err != nil {
				t.Fatal(err)
			}
			if title != want || isbn != fileISBN {
				t.Fatalf("edits %q isbn %v, want %q and the new file's %v", title, isbn, want, fileISBN)
			}
			if onOld {
				var fileTitle, fvISBN string
				var url sql.NullString
				if err := e.st.R.QueryRow(`SELECT json_extract(file_values, '$.title'), json_extract(file_values, '$.isbn'), cover_url FROM book_metadata WHERE book_id = ?`, old).Scan(&fileTitle, &fvISBN, &url); err != nil {
					t.Fatal(err)
				}
				if fileTitle != "Dune" || fvISBN != fileISBN.String || url.Valid {
					t.Fatalf("stored file details: %q %q, cover %v", fileTitle, fvISBN, url)
				}
			}
		})
	}
}
