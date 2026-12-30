package kepub

import (
	"reflect"
	"testing"

	"bookserver/internal/epub/epubtest"
)

// filled reads what is recorded per book: "yes", "no" or "unknown".
func (h *harness) filled(t *testing.T) map[int64]string {
	t.Helper()
	rows, err := h.st.R.Query("SELECT book_id, CASE contents_filled WHEN 1 THEN 'yes' WHEN 0 THEN 'no' ELSE 'unknown' END FROM kepub_status")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var v string
		if err := rows.Scan(&id, &v); err != nil {
			t.Fatal(err)
		}
		out[id] = v
	}
	return out
}

func TestConversionRecordsFilledContents(t *testing.T) {
	h := newHarness(t)
	h.addBook(t, 1, "Whole", epubtest.Make(epubtest.Book{Title: "Whole", Chapters: []epubtest.Chapter{{Title: "Chapter 1"}, {Title: "Chapter 2"}}}))
	h.addBook(t, 2, "Boats", boatBook("", shortNCX, ""))
	for _, id := range []int64{1, 2} {
		if ok, _, err := h.svc.convert(t.Context(), h.book(t, id)); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	want := map[int64]string{1: "no", 2: "yes"}
	if got := h.filled(t); !reflect.DeepEqual(got, want) {
		t.Errorf("after converting: %v", got)
	}

	// KEPUBs made before this was recorded are compared with their EPUBs.
	h.exec(t, "UPDATE kepub_status SET contents_filled = NULL")
	h.svc.recordContents(t.Context())
	if got := h.filled(t); !reflect.DeepEqual(got, want) {
		t.Errorf("worked out later: %v", got)
	}
}

func TestUpgradeRecordsFilledContents(t *testing.T) {
	h := newHarness(t)
	whole := epubtest.Make(epubtest.Book{Title: "Whole", Chapters: []epubtest.Chapter{{Title: "Chapter 1"}, {Title: "Chapter 2"}}})
	boats := boatBook("", shortNCX, "")
	for _, b := range []struct {
		id    int64
		title string
		data  []byte
	}{{1, "Whole", whole}, {2, "Boats", boats}} {
		old := h.addOld(t, b.id, b.title, b.data, b.data, beforeContents)
		if done, _, err := h.svc.upgrade(t.Context(), old); !done || err != nil {
			t.Fatal(done, err)
		}
	}
	if got := h.filled(t); !reflect.DeepEqual(got, map[int64]string{1: "no", 2: "yes"}) {
		t.Errorf("%v", got)
	}
}
