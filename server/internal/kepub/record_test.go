package kepub

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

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

// A file that is no book says nothing about its list: it stays unknown.
func TestBrokenFilesStayUnknown(t *testing.T) {
	h := newHarness(t)
	for id, title := range map[int64]string{1: "BadKepub", 2: "BadEpub"} {
		h.addBook(t, id, title, boatBook("", shortNCX, ""))
		if ok, _, err := h.svc.convert(t.Context(), h.book(t, id)); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	for _, f := range []string{h.book(t, 1).Files["kepub"].Path, h.book(t, 2).Files["epub"].Path} {
		if err := os.WriteFile(filepath.Join(h.paths.Root, f), []byte("not a zip"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h.exec(t, "UPDATE kepub_status SET contents_filled = NULL")
	h.svc.recordContents(t.Context())
	if got := h.filled(t); !reflect.DeepEqual(got, map[int64]string{1: "unknown", 2: "unknown"}) {
		t.Errorf("%v", got)
	}
}

// A conversion that fails while the files are read removes the KEPUB; what was
// read from it must not be written afterwards.
func TestRecordDoesNotOverwriteAFailedConversion(t *testing.T) {
	h := newHarness(t)
	h.addBook(t, 1, "Boats", boatBook("", shortNCX, ""))
	if ok, _, err := h.svc.convert(t.Context(), h.book(t, 1)); !ok || err != nil {
		t.Fatal(ok, err)
	}
	h.exec(t, "UPDATE kepub_status SET contents_filled = NULL")

	// Hold the one writer, so the scan reads and then waits to write.
	tx, err := h.st.W.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	waits := h.st.W.Stats().WaitCount
	done := make(chan struct{})
	go func() { h.svc.recordContents(t.Context()); close(done) }()
	for deadline := time.Now().Add(10 * time.Second); h.st.W.Stats().WaitCount == waits; {
		if time.Now().After(deadline) {
			t.Fatal("the scan never wrote")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := tx.Exec("DELETE FROM book_files WHERE format = 'kepub'; UPDATE kepub_status SET error = 'broken'"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	<-done
	if got := h.filled(t); got[1] != "unknown" {
		t.Errorf("%v", got)
	}
}
