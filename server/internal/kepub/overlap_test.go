package kepub

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bookserver/internal/epub/epubtest"
	"bookserver/internal/jobs"
	"bookserver/internal/jobs/jobstest"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// overlapHarness runs the service's jobs on two workers, as the server does,
// with every conversion held by a gate after its job loaded the book.
func overlapHarness(t *testing.T) (*harness, *jobstest.Gate) {
	t.Helper()
	h := newHarness(t)
	h.jm = jobs.NewManager(h.st, 2, func(j dbq.Job) {
		if j.Status == "done" || j.Status == "failed" {
			h.done <- j
		}
	})
	h.svc.Jobs = h.jm
	h.jm.Register(KindKepubify, h.svc.Kind())
	g := jobstest.NewGate()
	h.svc.converting = func(ctx context.Context, r *jobs.Run, b *store.BookMeta) { _ = g.Hold(ctx, r.ID()) }
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { h.jm.Run(ctx); close(stopped) }()
	t.Cleanup(func() { cancel(); <-stopped })
	return h, g
}

func (h *harness) waitDone(t *testing.T) dbq.Job {
	t.Helper()
	select {
	case j := <-h.done:
		return j
	case <-time.After(30 * time.Second):
		t.Fatal("no kepubify job finished within 30s")
		return dbq.Job{}
	}
}

// startTwo queues a conversion of book 1, holds it after it loaded the book,
// calls between, then queues a second one. It reports the second job's id
// if it started while the first was held (BS-08: it must not).
func startTwo(t *testing.T, h *harness, g *jobstest.Gate, between func()) (first, second int64, overlapped bool) {
	t.Helper()
	ctx := context.Background()
	if err := h.svc.enqueueStale(ctx, []int64{1}); err != nil {
		t.Fatal(err)
	}
	first = g.WaitStarted(t)
	between()
	if err := h.svc.enqueueStale(ctx, []int64{1}); err != nil {
		t.Fatal(err)
	}
	second, overlapped = g.Started(t, 300*time.Millisecond)
	if overlapped {
		t.Errorf("BS-08: two conversions of the same book ran at once")
	}
	return first, second, overlapped
}

// BS-08: a conversion that loaded the book before a rename can't finish
// after the conversion of the renamed book: conversions run one at a time,
// so the served KEPUB ends up with the newest details.
func TestConversionsDoNotOverlapOlderNeverWins(t *testing.T) {
	h, g := overlapHarness(t)
	h.addBook(t, 1, "Alpha", epubtest.Make(epubtest.Book{Title: "Alpha", Version: "3.0", Extra: "Text. More."}))
	a, b, overlapped := startTwo(t, h, g, func() {
		if _, err := h.st.W.Exec(`UPDATE books SET title = 'Alpha B' WHERE id = 1`); err != nil {
			t.Fatal(err)
		}
	})
	if overlapped { // what used to happen: the older one finishes last
		g.Release(b)
		h.waitDone(t)
		g.Release(a)
		h.waitDone(t)
	} else {
		g.Release(a)
		h.waitDone(t)
		g.Release(g.WaitStarted(t)) // the second job converts the renamed book
		h.waitDone(t)
	}
	cur := h.book(t, 1)
	if Stale(cur) {
		t.Errorf("the served KEPUB is out of date")
	}
	k, ok := cur.Files["kepub"]
	if !ok {
		t.Fatal("no KEPUB")
	}
	if opf := kepubOPF(t, filepath.Join(h.paths.Root, k.Path)); !strings.Contains(opf, "Alpha B") {
		t.Errorf("the served KEPUB has the old title")
	}
}

// BS-08: a second conversion queued while one runs waits for it, then finds
// the book current and leaves it alone, so a one-off read error at that
// moment can't drop the good KEPUB the first one just made.
func TestConversionsDoNotOverlapFailureKeepsGoodFile(t *testing.T) {
	h, g := overlapHarness(t)
	h.addBook(t, 1, "Alpha", epubtest.Make(epubtest.Book{Title: "Alpha", Version: "3.0", Extra: "Text. More."}))
	epub := filepath.Join(h.paths.Root, h.book(t, 1).Files["epub"].Path)
	a, b, overlapped := startTwo(t, h, g, func() {})
	g.Release(a)
	if j := h.waitDone(t); j.ID != a {
		t.Fatalf("job %d finished first, want %d", j.ID, a)
	}
	good := filepath.Join(h.paths.Root, h.book(t, 1).Files["kepub"].Path)
	// The EPUB can't be read for a moment (it comes back afterwards).
	if err := os.Rename(epub, epub+".away"); err != nil {
		t.Fatal(err)
	}
	if overlapped {
		g.Release(b)
	}
	h.waitDone(t)
	if err := os.Rename(epub+".away", epub); err != nil {
		t.Fatal(err)
	}
	cur := h.book(t, 1)
	if _, has := cur.Files["kepub"]; !has || Stale(cur) || (cur.Kepub != nil && cur.Kepub.Error != "") {
		t.Errorf("the book lost its KEPUB: files %v, status %+v", cur.Files, cur.Kepub)
	}
	if _, err := os.Stat(good); err != nil {
		t.Errorf("the good KEPUB was deleted: %v", err)
	}
}
