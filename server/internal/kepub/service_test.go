package kepub

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/epub/epubtest"
	"bookserver/internal/events"
	"bookserver/internal/jobs"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
	"bookserver/internal/store/storetest"
)

// Convert writes the KEPUB atomically: a valid EPUB zip (mimetype first)
// whose size and SHA-256 are the ones returned, with the library's ISBN in
// its package document and no temporary file left behind.
func TestConvertResult(t *testing.T) {
	dir := t.TempDir()
	tmp := filepath.Join(dir, "tmp")
	if err := os.Mkdir(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "in.epub")
	if err := os.WriteFile(src, epubtest.Make(epubtest.Book{Title: "In", Version: "3.0", Extra: "One sentence. Another one."}), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "books", "u1", "In.kepub.epub")
	res, err := Convert(context.Background(), src, dst, tmp, Metadata{Title: "In", ISBN: "9780306406157"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if res.Size != int64(len(data)) || res.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("result %+v does not describe the file (%d bytes)", res, len(data))
	}
	zr, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if len(zr.File) == 0 || zr.File[0].Name != "mimetype" {
		t.Fatalf("first entry is not mimetype")
	}
	rc, _ := zr.File[0].Open()
	mt, _ := io.ReadAll(rc)
	rc.Close()
	if string(mt) != "application/epub+zip" {
		t.Errorf("mimetype %q", mt)
	}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, ".opf") {
			rc, _ := f.Open()
			opf, _ := io.ReadAll(rc)
			rc.Close()
			if !strings.Contains(string(opf), "urn:isbn:9780306406157") {
				t.Errorf("ISBN not written:\n%s", opf)
			}
		}
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

// A file that is not an EPUB is an error; nothing is written.
func TestConvertNotEPUB(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "in.epub")
	if err := os.WriteFile(src, []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out.kepub.epub")
	if _, err := Convert(context.Background(), src, dst, dir, Metadata{Title: "T"}); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Errorf("destination written: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "kepub-*")); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

// ---- Service ----

type harness struct {
	svc   *Service
	st    *store.Store
	paths config.Paths
	jm    *jobs.Manager
	done  chan dbq.Job

	mu      sync.Mutex
	library [][]int64 // ids of each Library("updated", ids) call
}

func newHarness(t *testing.T) *harness {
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
	h := &harness{st: st, paths: paths, done: make(chan dbq.Job, 16)}
	h.jm = jobs.NewManager(st, 1, func(j dbq.Job) {
		if j.Status == "done" || j.Status == "failed" {
			h.done <- j
		}
	})
	h.svc = &Service{Store: st, Paths: paths, Jobs: h.jm, Events: events.NewBroker(), Library: func(action string, ids []int64) {
		if action != "updated" {
			t.Errorf("library action %q", action)
		}
		h.mu.Lock()
		h.library = append(h.library, append([]int64{}, ids...))
		h.mu.Unlock()
	}}
	h.jm.Register(KindKepubify, h.svc.Kind())
	return h
}

// addBook stores a book; epubData nil = a book without an EPUB file.
func (h *harness) addBook(t *testing.T, id int64, title string, epubData []byte) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	u := "uuid-" + title
	if _, err := h.st.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, u, title, title, now, now); err != nil {
		t.Fatal(err)
	}
	if epubData == nil {
		return
	}
	rel := filepath.Join("books", u, title+".epub")
	if err := os.MkdirAll(filepath.Join(h.paths.Root, "books", u), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.paths.Root, rel), epubData, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(epubData)
	if _, err := h.st.W.ExecContext(ctx, `INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES (?, 'epub', ?, ?, ?, ?)`,
		id, rel, len(epubData), hex.EncodeToString(sum[:]), now); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) book(t *testing.T, id int64) *store.BookMeta {
	t.Helper()
	bs, err := h.st.LoadBookMeta(context.Background(), []int64{id})
	if err != nil || len(bs) != 1 {
		t.Fatalf("load %d: %v %v", id, bs, err)
	}
	return bs[0]
}

type jobRow struct {
	Title  string
	Params jobParams
}

func (h *harness) jobs(t *testing.T) []jobRow {
	t.Helper()
	rows, err := h.st.R.Query(`SELECT title, params FROM jobs WHERE kind = ? ORDER BY id`, KindKepubify)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []jobRow
	for rows.Next() {
		var j jobRow
		var p string
		if err := rows.Scan(&j.Title, &p); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(p), &j.Params); err != nil {
			t.Fatal(err)
		}
		out = append(out, j)
	}
	return out
}

// runJobs runs the job manager until n jobs have finished.
func (h *harness) runJobs(t *testing.T, n int) []dbq.Job {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { h.jm.Run(ctx); close(stopped) }()
	defer func() { cancel(); <-stopped }()
	var out []dbq.Job
	timeout := time.After(60 * time.Second)
	for len(out) < n {
		select {
		case j := <-h.done:
			out = append(out, j)
		case <-timeout:
			t.Fatalf("only %d of %d jobs finished", len(out), n)
		}
	}
	return out
}

// The service queues only books whose KEPUB is missing or stale, converts
// them in a job (a broken EPUB is recorded as failed and then left alone),
// tells the library which books changed, and queues a book again when its
// metadata changes; force converts every book again.
func TestServiceConvertsStaleBooks(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.addBook(t, 1, "Alpha", epubtest.Make(epubtest.Book{Title: "Alpha", Version: "3.0", Extra: "Alpha text. More."}))
	h.addBook(t, 2, "Beta", []byte("this is not an EPUB"))
	h.addBook(t, 3, "Gamma", nil)

	if err := h.svc.ConvertAll(ctx, false); err != nil {
		t.Fatal(err)
	}
	if js := h.jobs(t); len(js) != 1 || !reflect.DeepEqual(js[0].Params.BookIDs, []int64{1, 2}) || js[0].Title != "Converting 2 books for Kobo" {
		t.Fatalf("jobs %+v", js)
	}
	fin := h.runJobs(t, 1)
	var res struct {
		Converted int      `json:"converted"`
		Failed    []string `json:"failed"`
	}
	if fin[0].Status != "done" || json.Unmarshal([]byte(fin[0].Result.String), &res) != nil || res.Converted != 1 || !reflect.DeepEqual(res.Failed, []string{"Beta"}) {
		t.Fatalf("job %+v", fin[0])
	}

	alpha := h.book(t, 1)
	k, ok := alpha.Files["kepub"]
	if !ok || k.Path != filepath.Join("books", "uuid-Alpha", "Alpha.kepub.epub") || Stale(alpha) {
		t.Fatalf("alpha: %+v stale=%v", alpha.Files, Stale(alpha))
	}
	if st, err := os.Stat(filepath.Join(h.paths.Root, k.Path)); err != nil || st.Size() != k.Size {
		t.Fatalf("kepub file: %v %v", st, err)
	}
	beta := h.book(t, 2)
	if _, has := beta.Files["kepub"]; has || beta.Kepub == nil || beta.Kepub.Error == "" || Stale(beta) {
		t.Fatalf("beta: %+v %+v", beta.Files, beta.Kepub)
	}
	h.mu.Lock()
	var told []int64 // the job may report in more than one batch
	for _, ids := range h.library {
		told = append(told, ids...)
	}
	h.mu.Unlock()
	if !reflect.DeepEqual(told, []int64{1, 2}) {
		t.Errorf("library told about %v, want [1 2]", told)
	}

	sum, err := h.svc.Summary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Books != 2 || sum.Ready != 1 || sum.Pending != 0 || len(sum.Failed) != 1 || sum.Failed[0].BookID != 2 || sum.Failed[0].Title != "Beta" {
		t.Fatalf("summary %+v", sum)
	}

	// Nothing is stale: nothing queued.
	if err := h.svc.ConvertAll(ctx, false); err != nil {
		t.Fatal(err)
	}
	if n := len(h.jobs(t)); n != 1 {
		t.Fatalf("%d jobs after a check with nothing stale", n)
	}

	// New metadata: converted again, with the new title inside.
	if _, err := h.st.W.Exec(`UPDATE books SET title = 'Alpha Revised' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if sum, _ := h.svc.Summary(ctx); sum.Pending != 1 {
		t.Fatalf("summary after a rename: %+v", sum)
	}
	if err := h.svc.ConvertAll(ctx, false); err != nil {
		t.Fatal(err)
	}
	js := h.jobs(t)
	if len(js) != 2 || !reflect.DeepEqual(js[1].Params.BookIDs, []int64{1}) || js[1].Title != "Converting Alpha Revised for Kobo" {
		t.Fatalf("jobs %+v", js)
	}
	h.runJobs(t, 1)
	alpha = h.book(t, 1)
	if Stale(alpha) || !strings.Contains(kepubOPF(t, filepath.Join(h.paths.Root, alpha.Files["kepub"].Path)), "Alpha Revised") {
		t.Fatalf("renamed book not converted again")
	}

	// Force: every book with an EPUB, failed ones included.
	if err := h.svc.ConvertAll(ctx, true); err != nil {
		t.Fatal(err)
	}
	if js := h.jobs(t); len(js) != 3 || !reflect.DeepEqual(js[2].Params.BookIDs, []int64{1, 2}) {
		t.Fatalf("forced jobs %+v", js)
	}
}

func kepubOPF(t *testing.T, path string) string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, ".opf") {
			rc, _ := f.Open()
			data, _ := io.ReadAll(rc)
			rc.Close()
			return string(data)
		}
	}
	t.Fatal("no package document")
	return ""
}

// Started, the service checks the whole library, then every book a
// library event names: new books get a kepubify job without anyone
// calling the service.
func TestServiceStartWatchesLibrary(t *testing.T) {
	h := newHarness(t)
	h.addBook(t, 1, "First", epubtest.Make(epubtest.Book{Title: "First"}))
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { h.svc.Start(ctx); close(stopped) }()
	defer func() { cancel(); <-stopped }()

	waitJobs := func(n int) []jobRow {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for {
			js := h.jobs(t)
			if len(js) >= n || time.Now().After(deadline) {
				return js
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	if js := waitJobs(1); len(js) != 1 || !reflect.DeepEqual(js[0].Params.BookIDs, []int64{1}) {
		t.Fatalf("start-up check: %+v", js)
	}
	h.addBook(t, 2, "Second", epubtest.Make(epubtest.Book{Title: "Second"}))
	h.svc.Events.Publish("library", map[string]any{"action": "added", "bookIds": []int64{2}})
	if js := waitJobs(2); len(js) != 2 || !reflect.DeepEqual(js[1].Params.BookIDs, []int64{2}) {
		t.Fatalf("after a library event: %+v", js)
	}
}
