package content

import (
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

// A book deleted while a job reads it does not stay in the index: its
// removal was handled before the job stored the text (pass-6 review, point
// 15). It would count as a find in every search until the next start.
func TestBookDeletedWhileIndexed(t *testing.T) {
	for name, epub := range map[string][]byte{
		"readable": bookEPUB("Gone", chapter{"One", "harbour words"}),
		"broken":   []byte("not a zip"),
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			h := newHarness(t)
			h.addBook(t, 1, "Gone", epub)
			h.addBook(t, 2, "Kept", bookEPUB("Kept", chapter{"One", "harbour lights"}))
			h.svc.storing = func(id int64) {
				if id != 1 {
					return
				}
				// What deleting a book does: the row goes, then the index
				// is told (Start, on the library event).
				if _, err := h.st.W.Exec("DELETE FROM books WHERE id = 1"); err != nil {
					t.Error(err)
				}
				if err := h.svc.Index.Remove(ctx, 1); err != nil {
					t.Error(err)
				}
			}
			if err := h.svc.enqueueStale(ctx, []int64{1, 2}); err != nil {
				t.Fatal(err)
			}
			j := h.runJobs(t, 1)[0]
			if j.Status != "done" {
				t.Fatalf("job: %+v", j)
			}
			states, err := h.svc.Index.States(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := states[1]; ok || len(states) != 1 {
				t.Errorf("indexed %v, want only book 2", states)
			}
			hits, total, err := h.svc.Search(ctx, "harbour", 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			if total != 1 || len(hits) != 1 || hits[0].BookID != 2 {
				t.Errorf("search found %d book(s): %+v, want only book 2", total, hits)
			}
			var res struct {
				Indexed int
				Failed  []string
			}
			if err := json.Unmarshal([]byte(j.Result.String), &res); err != nil {
				t.Fatal(err)
			}
			if res.Indexed != 1 || len(res.Failed) != 0 {
				t.Errorf("job result %+v, want 1 indexed and none failed", res)
			}
		})
	}
}

// A new file for a book whose old file is just being read wins, however long
// that takes: its job waits. Before, it could finish first, and the old text
// then replaced the new one for good.
func TestBookReplacedWhileIndexed(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t)
	h.addBook(t, 1, "Replaced", bookEPUB("Old", chapter{"One", "old harbour"}))
	var first atomic.Bool
	h.svc.storing = func(id int64) {
		if first.Swap(true) {
			return
		}
		h.setEPUB(t, id, "Replaced", bookEPUB("New", chapter{"One", "fresh lighthouse"}))
		if err := h.svc.enqueueStale(ctx, []int64{id}); err != nil { // Start, on the library event
			t.Error(err)
		}
		// Give the second job the chance to overtake this one.
		for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if _, n, err := h.svc.Search(ctx, "lighthouse", 0, 10); err == nil && n > 0 {
				return
			}
		}
	}
	if err := h.svc.enqueueStale(ctx, []int64{1}); err != nil {
		t.Fatal(err)
	}
	for _, j := range h.runJobs(t, 2) {
		if j.Status != "done" {
			t.Fatalf("job: %+v", j)
		}
	}
	for word, want := range map[string]int{"harbour": 0, "lighthouse": 1} {
		if _, n, err := h.svc.Search(ctx, word, 0, 10); err != nil || n != want {
			t.Errorf("%q: %d found, want %d (%v)", word, n, want, err)
		}
	}
}
