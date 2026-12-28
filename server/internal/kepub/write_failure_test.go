package kepub

import (
	"bytes"
	"errors"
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
				d, err := describe(filepath.Join(h.paths.Root, before.Files["epub"].Path)) // as if it had been imported so
				if err != nil {
					t.Fatal(err)
				}
				h.exec(t, "UPDATE book_files SET sha256='"+d.SHA256+"' WHERE book_id=1 AND format='epub'")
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

// An EPUB that broke on the disk after its import does not take the KEPUB with
// it. The other books go on, and once the EPUB is back, so does this one.
func TestDamagedEPUBKeepsKepub(t *testing.T) {
	data := boatBook("", shortNCX, "")
	for name, damaged := range map[string][]byte{"cut short": data[:len(data)/2], "overwritten": bytes.Repeat([]byte("x"), len(data))} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			before := h.addOld(t, 1, "Boats", data, data, beforeContents)
			h.addOld(t, 2, "More Boats", data, data, beforeContents)
			source := filepath.Join(h.paths.Root, before.Files["epub"].Path)
			if err := os.WriteFile(source, damaged, 0o644); err != nil {
				t.Fatal(err)
			}
			h.exec(t, "UPDATE books SET title='Boats, renamed' WHERE id=1")
			run := func() string {
				if err := h.svc.ConvertAll(t.Context(), false); err != nil {
					t.Fatal(err)
				}
				return h.runJobs(t, 1)[0].Status
			}
			if status := run(); status != "failed" {
				t.Errorf("job %s", status)
			}
			got, file := h.book(t, 1), before.Files["kepub"]
			if d, err := describe(filepath.Join(h.paths.Root, file.Path)); err != nil || d.SHA256 != file.SHA256 || got.Files["kepub"] != file || !Stale(got) {
				t.Errorf("KEPUB %+v (%+v, %v), was %+v", got.Files["kepub"], d, err, file)
			}
			if Stale(h.book(t, 2)) {
				t.Error("the other book was not brought up to date")
			}
			if err := os.WriteFile(source, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if status := run(); status != "done" || Stale(h.book(t, 1)) {
				t.Errorf("with the EPUB back: job %s", status)
			}
		})
	}
}

// Another good EPUB in the place of the book's own, as after a wrong restore,
// does not take the place of its KEPUB.
func TestOtherEPUBKeepsKepub(t *testing.T) {
	h := newHarness(t)
	data := boatBook("", shortNCX, "")
	b := h.addOld(t, 1, "Boats", data, data, beforeContents)
	source, kepub := filepath.Join(h.paths.Root, b.Files["epub"].Path), filepath.Join(h.paths.Root, b.Files["kepub"].Path)
	other := epubtest.Make(epubtest.Book{Title: "Other", Chapters: []epubtest.Chapter{{Title: "The Lamp"}}})
	if err := os.WriteFile(source, other, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.ConvertAll(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	h.runJobs(t, 1)
	after := h.book(t, 1)
	if _, err := os.Stat(kepub); err != nil || after.Files["kepub"] != b.Files["kepub"] || !Stale(after) {
		t.Fatalf("the KEPUB went: %v %+v", err, after.Files["kepub"])
	}
	if got := h.kepubs(t); len(got) != 1 {
		t.Errorf("files left behind: %v", got)
	}
	if err := os.WriteFile(source, data, 0o644); err != nil { // the right one is back
		t.Fatal(err)
	}
	if err := h.svc.ConvertAll(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	h.runJobs(t, 1)
	if after := h.book(t, 1); Stale(after) || after.Kepub.Error != "" {
		t.Errorf("not brought up to date: %+v", after.Kepub)
	}
}

// An EPUB that can't be read when it is checked is no reason to stop either.
func TestCheckSource(t *testing.T) {
	h := newHarness(t)
	data := boatBook("", shortNCX, "")
	source := h.addOld(t, 1, "Boats", data, data, beforeContents).Files["epub"]
	if err := h.svc.checkSource(source); err != nil {
		t.Error(err)
	}
	if err := os.Remove(filepath.Join(h.paths.Root, source.Path)); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.checkSource(source); !errors.Is(err, errDamaged) || !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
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
