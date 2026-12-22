package content

import (
	"encoding/json"
	"testing"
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
