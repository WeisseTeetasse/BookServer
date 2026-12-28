package kepub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bookserver/internal/epub/epubtest"
)

// The KEPUBs of book 1 on disk.
func (h *harness) kepubs(t *testing.T) []string {
	t.Helper()
	b := h.book(t, 1)
	m, err := filepath.Glob(filepath.Join(h.paths.Root, filepath.Dir(b.Files["epub"].Path), "*.kepub.epub"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (h *harness) exec(t *testing.T, q string) {
	t.Helper()
	if _, err := h.st.W.Exec(q); err != nil {
		t.Fatal(err)
	}
}

// A database write that fails after a new conversion (or while a failed
// conversion is recorded) leaves the book with the KEPUB it had: the row
// names it, and the file is there, unchanged.
func TestKepubSurvivesFailedWrite(t *testing.T) {
	for _, c := range []struct{ name, trigger, breakEPUB string }{
		{"new conversion", "CREATE TRIGGER fail_write BEFORE UPDATE ON book_files WHEN NEW.format='kepub' BEGIN SELECT RAISE(ABORT,'forced failure'); END", ""},
		{"status row", "CREATE TRIGGER fail_write BEFORE UPDATE ON kepub_status BEGIN SELECT RAISE(ABORT,'forced failure'); END", ""},
		{"failed conversion", "CREATE TRIGGER fail_write BEFORE UPDATE ON kepub_status BEGIN SELECT RAISE(ABORT,'forced failure'); END", "not a zip"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.addBook(t, 1, "Alpha", epubtest.Make(epubtest.Book{Title: "Alpha", Version: "3.0", Extra: "Alpha text. More."}))
			if ok, _, err := h.svc.convert(t.Context(), h.book(t, 1)); !ok || err != nil {
				t.Fatal(ok, err)
			}
			before := h.book(t, 1)
			path := filepath.Join(h.paths.Root, before.Files["kepub"].Path)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if c.breakEPUB != "" {
				if err := os.WriteFile(filepath.Join(h.paths.Root, before.Files["epub"].Path), []byte(c.breakEPUB), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			h.exec(t, "UPDATE books SET title='Alpha, renamed' WHERE id=1")
			h.exec(t, c.trigger)
			if _, _, err := h.svc.convert(t.Context(), h.book(t, 1)); err == nil || !strings.Contains(err.Error(), "forced failure") {
				t.Fatalf("convert: %v", err)
			}
			if got := h.book(t, 1).Files["kepub"]; got != before.Files["kepub"] {
				t.Fatalf("the row changed: %+v", got)
			}
			now, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("the library names a KEPUB that is gone: %v", err)
			}
			if string(now) != string(data) {
				t.Error("the KEPUB in use was overwritten")
			}
			if l := h.kepubs(t); len(l) != 1 {
				t.Errorf("files left behind: %v", l)
			}

			// Once the database works again, the next try succeeds.
			if c.breakEPUB != "" {
				return
			}
			h.exec(t, "DROP TRIGGER fail_write")
			if ok, _, err := h.svc.convert(t.Context(), h.book(t, 1)); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if Stale(h.book(t, 1)) {
				t.Error("still out of date")
			}
		})
	}
}

// Converting again and again keeps exactly one KEPUB per book, the one the
// library names, and a file left by a crash does not stay.
func TestKepubReplacedFilesGo(t *testing.T) {
	h := newHarness(t)
	h.addBook(t, 1, "Alpha", epubtest.Make(epubtest.Book{Title: "Alpha", Version: "3.0", Extra: "Alpha text. More."}))
	for i := range 4 {
		if i == 2 {
			b := h.book(t, 1)
			left := filepath.Join(h.paths.Root, newKepubPath(b.Files["epub"].Path, b.Files["kepub"].Path))
			if err := os.WriteFile(left, []byte("half"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if ok, _, err := h.svc.convert(t.Context(), h.book(t, 1)); !ok || err != nil {
			t.Fatal(ok, err)
		}
		f := h.book(t, 1).Files["kepub"]
		l := h.kepubs(t)
		if len(l) != 1 || l[0] != filepath.Join(h.paths.Root, f.Path) {
			t.Fatalf("round %d: files %v, the library names %s", i, l, f.Path)
		}
		if st, err := os.Stat(l[0]); err != nil || st.Size() != f.Size {
			t.Fatalf("round %d: %v %v, want %d bytes", i, st, err, f.Size)
		}
	}
}
