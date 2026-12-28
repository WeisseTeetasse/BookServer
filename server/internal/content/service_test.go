package content

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/events"
	"bookserver/internal/jobs"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
	"bookserver/internal/store/storetest"
)

type harness struct {
	svc   *Service
	st    *store.Store
	paths config.Paths
	jm    *jobs.Manager
	done  chan dbq.Job
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()
	paths := config.NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := storetest.Open(ctx, paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ix, err := Open(ctx, paths.ContentDB, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	h := &harness{st: st, paths: paths, done: make(chan dbq.Job, 16)}
	h.jm = jobs.NewManager(st, 2, func(j dbq.Job) {
		if j.Status == "done" || j.Status == "failed" {
			h.done <- j
		}
	})
	h.svc = &Service{Store: st, Paths: paths, Jobs: h.jm, Events: events.NewBroker(), Index: ix}
	h.jm.Register(KindIndex, h.svc.Kind())
	return h
}

// addBook stores a book with the given EPUB bytes (nil: no EPUB file).
func (h *harness) addBook(t *testing.T, id int64, title string, data []byte) {
	t.Helper()
	now := time.Now().UTC()
	u := "uuid-" + title
	if _, err := h.st.W.Exec(`INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, u, title, title, now, now); err != nil {
		t.Fatal(err)
	}
	if data != nil {
		h.setEPUB(t, id, title, data)
	}
}

// setEPUB writes the book's EPUB file and its book_files row (new or replaced).
func (h *harness) setEPUB(t *testing.T, id int64, title string, data []byte) {
	t.Helper()
	rel := filepath.Join("books", "uuid-"+title, title+".epub")
	if err := os.MkdirAll(filepath.Join(h.paths.Root, filepath.Dir(rel)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.paths.Root, rel), data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if _, err := h.st.W.Exec(`INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES (?, 'epub', ?, ?, ?, ?)
		ON CONFLICT (book_id, format) DO UPDATE SET path = excluded.path, size = excluded.size, sha256 = excluded.sha256`,
		id, rel, len(data), hex.EncodeToString(sum[:]), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
}

type jobRow struct {
	Title  string
	Params jobParams
}

func (h *harness) jobs(t *testing.T) []jobRow {
	t.Helper()
	rows, err := h.st.R.Query(`SELECT title, params FROM jobs WHERE kind = ? ORDER BY id`, KindIndex)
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

func hasHit(ps []Part, word string) bool {
	for _, p := range ps {
		if p.Hit && strings.EqualFold(p.Text, word) {
			return true
		}
	}
	return false
}

// The index job reads new EPUBs (a broken one is recorded, not retried),
// books without an EPUB are skipped; search gives one row per book, best
// first, with the number of chapters that match and up to two passages
// from the best ones; a book's own search lists its passages in reading
// order; words on different pages do not match.
func TestServiceIndexAndSearch(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.addBook(t, 1, "Dragons", bookEPUB("Dragons",
		chapter{"Waking", "The dragon woke in the cave."},
		chapter{"Flight", "Another dragon flew over the hills."},
		chapter{"Quiet", "No beasts here at all."},
		chapter{"Return", "At last the dragon came home."}))
	h.addBook(t, 2, "Gardens", bookEPUB("Gardens", chapter{"Fruit", "A dragon fruit grew in the garden."}))
	h.addBook(t, 3, "Broken", []byte("not an EPUB"))
	h.addBook(t, 4, "Paper", nil)

	if err := h.svc.enqueueStale(ctx, []int64{1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	if js := h.jobs(t); len(js) != 1 || !reflect.DeepEqual(js[0].Params.BookIDs, []int64{1, 2, 3}) || js[0].Title != "Indexing the text of 3 books" {
		t.Fatalf("jobs %+v", js)
	}
	fin := h.runJobs(t, 1)
	var res struct {
		Indexed int      `json:"indexed"`
		Failed  []string `json:"failed"`
	}
	if fin[0].Status != "done" || json.Unmarshal([]byte(fin[0].Result.String), &res) != nil || res.Indexed != 2 || !reflect.DeepEqual(res.Failed, []string{"Broken"}) {
		t.Fatalf("job %+v", fin[0])
	}

	st, err := h.svc.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Books != 3 || st.Indexed != 3 || st.Stats.Books != 3 || st.Stats.Failed != 1 {
		t.Fatalf("status %+v", st)
	}
	for id, want := range map[int64]bool{1: true, 2: true, 3: false, 4: false} {
		if got, err := h.svc.Indexed(ctx, id); err != nil || got != want {
			t.Errorf("Indexed(%d) = %v, %v", id, got, err)
		}
	}
	// Nothing changed: nothing queued.
	if err := h.svc.enqueueStale(ctx, []int64{1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	if n := len(h.jobs(t)); n != 1 {
		t.Fatalf("%d jobs with nothing stale", n)
	}

	results, total, err := h.svc.Search(ctx, "dragon", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(results) != 2 || results[0].BookID != 1 || results[1].BookID != 2 {
		t.Fatalf("search: %d %+v", total, results)
	}
	if results[0].Pages != 3 || len(results[0].Snippets) != 2 || results[1].Pages != 1 || len(results[1].Snippets) != 1 {
		t.Fatalf("pages/snippets: %+v", results)
	}
	if p0, p1 := results[0].Snippets[0].Page, results[0].Snippets[1].Page; p0 == p1 {
		t.Errorf("both passages from page %d", p0)
	}
	for _, r := range results {
		for _, s := range r.Snippets {
			if !hasHit(s.Parts, "dragon") || s.Title == "" {
				t.Errorf("snippet %+v", s)
			}
		}
	}
	if results, total, _ := h.svc.Search(ctx, "dragon", 1, 1); total != 2 || len(results) != 1 || results[0].BookID != 2 {
		t.Fatalf("second page: %d %+v", total, results)
	}
	if results, total, _ := h.svc.Search(ctx, "dragon", 5, 10); total != 2 || len(results) != 0 || results == nil {
		t.Fatalf("past the end: %d %+v", total, results)
	}
	if results, total, _ := h.svc.Search(ctx, "woke hills", 0, 10); total != 0 || len(results) != 0 {
		t.Fatalf("words on different pages matched: %+v", results)
	}

	ss, n, err := h.svc.SearchBook(ctx, 1, "dragon", 10)
	if err != nil {
		t.Fatal(err)
	}
	var pages []int
	var titles []string
	for _, s := range ss {
		pages = append(pages, s.Page)
		titles = append(titles, s.Title)
	}
	if n != 3 || !reflect.DeepEqual(pages, []int{0, 1, 3}) || !reflect.DeepEqual(titles, []string{"Waking", "Flight", "Return"}) {
		t.Fatalf("book search: %d %v %v", n, pages, titles)
	}
	if ss, _, _ := h.svc.SearchBook(ctx, 1, "dragon", 1); len(ss) != 1 || ss[0].Page != 0 {
		t.Fatalf("limit 1: %+v", ss)
	}
	for _, id := range []int64{3, 4, 99} {
		if ss, n, err := h.svc.SearchBook(ctx, id, "dragon", 10); err != nil || n != 0 || ss == nil || len(ss) != 0 {
			t.Errorf("book %d: %v %d %v", id, ss, n, err)
		}
	}

	// A changed EPUB is read again; Reindex queues every book.
	h.setEPUB(t, 2, "Gardens", bookEPUB("Gardens", chapter{"Fruit", "Only roses now."}))
	if err := h.svc.enqueueStale(ctx, []int64{1, 2}); err != nil {
		t.Fatal(err)
	}
	if js := h.jobs(t); len(js) != 2 || !reflect.DeepEqual(js[1].Params.BookIDs, []int64{2}) || js[1].Title != "Indexing the text of Gardens" {
		t.Fatalf("jobs after a change %+v", js)
	}
	h.runJobs(t, 1)
	if _, total, _ := h.svc.Search(ctx, "dragon", 0, 10); total != 1 {
		t.Fatalf("old text of a changed book still found")
	}
	if _, total, _ := h.svc.Search(ctx, "roses", 0, 10); total != 1 {
		t.Fatalf("new text not found")
	}
	if err := h.svc.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	if js := h.jobs(t); len(js) != 3 || !reflect.DeepEqual(js[2].Params.BookIDs, []int64{1, 2, 3, 4}) {
		t.Fatalf("reindex %+v", js)
	}
}

// Only a hand-made request has a negative offset or limit.
func TestSearchOutOfRange(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.addBook(t, 1, "Dragons", bookEPUB("Dragons", chapter{"Waking", "The dragon woke in the cave."}))
	if err := h.svc.enqueueStale(ctx, []int64{1}); err != nil {
		t.Fatal(err)
	}
	h.runJobs(t, 1)
	for _, tt := range []struct{ offset, limit, want int }{{-1, 10, 1}, {0, -1, 0}, {-5, -5, 0}, {1, 10, 0}} {
		got, total, err := h.svc.Search(ctx, "dragon", tt.offset, tt.limit)
		if err != nil || total != 1 || len(got) != tt.want {
			t.Errorf("offset %d, limit %d: %d of %d, %v; want %d of 1", tt.offset, tt.limit, len(got), total, err, tt.want)
		}
	}
}

// Started, the service drops books the library no longer has, queues the
// ones it lacks, and follows library events: a removed book leaves the
// index, a new one is queued.
func TestServiceStartFollowsLibrary(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h := newHarness(t)
	h.addBook(t, 1, "Kept", bookEPUB("Kept", chapter{"One", "kept words"}))
	h.addBook(t, 2, "Gone", bookEPUB("Gone", chapter{"One", "gone words"}))
	putText(t, h.svc.Index, 2, "gone words")
	putText(t, h.svc.Index, 99, "orphan words") // no longer in the library
	// Book 1's index entry is current; book 2's is not (other sha).
	var sha string
	if err := h.st.R.QueryRow(`SELECT sha256 FROM book_files WHERE book_id = 1`).Scan(&sha); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Index.Put(ctx, 1, sha, nil, nil); err != nil {
		t.Fatal(err)
	}

	stopped := make(chan struct{})
	go func() { h.svc.Start(ctx); close(stopped) }()
	defer func() { cancel(); <-stopped }()

	wait := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for: %s", what)
			}
		}
	}
	indexed := func(id int64) bool {
		states, _ := h.svc.Index.States(context.Background())
		_, ok := states[id]
		return ok
	}
	wait("orphan dropped", func() bool { return !indexed(99) })
	wait("stale book queued", func() bool { return len(h.jobs(t)) == 1 })
	if js := h.jobs(t); !reflect.DeepEqual(js[0].Params.BookIDs, []int64{2}) {
		t.Fatalf("queued %+v", js)
	}

	if _, err := h.st.W.Exec(`DELETE FROM books WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	h.svc.Events.Publish("library", map[string]any{"action": "removed", "bookIds": []int64{2}})
	h.addBook(t, 3, "New", bookEPUB("New", chapter{"One", "new words"}))
	h.svc.Events.Publish("library", map[string]any{"action": "added", "bookIds": []int64{3}})
	wait("removed book dropped", func() bool { return !indexed(2) })
	wait("new book queued", func() bool { return len(h.jobs(t)) == 2 })
	if js := h.jobs(t); !reflect.DeepEqual(js[1].Params.BookIDs, []int64{3}) {
		t.Fatalf("queued %+v", js)
	}
	if !indexed(1) {
		t.Fatal("a current book was dropped")
	}
}
