package importer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image/color"
	"io/fs"
	"mime/multipart"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/epub/epubtest"
	"bookserver/internal/store/dbq"
)

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// waitJob polls until the job has finished (done, failed or canceled).
func waitJob(t *testing.T, e *env, id int64) dbq.Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		j, err := e.st.RQ.GetJob(context.Background(), id)
		if err == nil && (j.Status == "done" || j.Status == "failed" || j.Status == "canceled") {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %d did not finish: %+v %v", id, j, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// stage sends files as one multipart upload through Stage.
func (e *env) stage(t *testing.T, dup string, files ...upload) Batch {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, f := range files {
		w, err := mw.CreateFormFile("files", f.name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(f.data)
	}
	mw.Close()
	b, err := e.im.Stage(context.Background(), multipart.NewReader(&body, mw.Boundary()), dup)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Only EPUB and KEPUB files are importable, whatever the case of the extension.
func TestImportableExtensions(t *testing.T) {
	for name, want := range map[string]bool{
		"Dune.epub":        true,
		"DUNE.EPUB":        true,
		"Dune.Epub":        true,
		"Dune.kepub":       true,
		"Dune.KEPUB":       true,
		"Dune.kepub.epub":  true,
		"dir/Dune.epub":    true,
		"notes.txt":        false,
		"Dune.TXT":         false,
		"Dune.pdf":         false,
		"Dune.mobi":        false,
		"Dune.kepub.zip":   false,
		"Dune.epub.txt":    false,
		"Dune":             false,
		"":                 false,
		"Dune.epub.backup": false,
	} {
		if got := Importable(name); got != want {
			t.Errorf("Importable(%q) = %v, want %v", name, got, want)
		}
	}
}

// Parts that are not EPUBs (by extension or content) are rejected with a
// readable reason that reaches the job result; uppercase extensions are fine.
func TestStageRejectsNonEPUBs(t *testing.T) {
	e := setup(t)
	real := dune("upper")
	b := e.stage(t, "",
		upload{"UPPER.EPUB", real},
		upload{"notes.txt", dune("txt")}, // a real EPUB, but named .txt
		upload{"report.pdf", []byte("%PDF-1.7")},
		upload{"fake.epub", []byte("this is plain text, not a zip")},
	)
	if len(b.Files) != 1 || b.Files[0].Name != "UPPER.EPUB" {
		t.Fatalf("staged %+v", b.Files)
	}
	reasons := map[string]string{}
	for _, f := range b.Rejected {
		reasons[f.File] = f.Error
	}
	if len(reasons) != 3 {
		t.Fatalf("rejected %+v", b.Rejected)
	}
	for _, name := range []string{"notes.txt", "report.pdf", "fake.epub"} {
		r := reasons[name]
		if !strings.Contains(r, "EPUB") || len(strings.Fields(r)) < 4 {
			t.Errorf("%s: reason %q is not a readable sentence about EPUBs", name, r)
		}
	}
	if !strings.Contains(reasons["notes.txt"], ".epub") || !strings.Contains(reasons["notes.txt"], ".kepub") {
		t.Errorf("extension reason should name the accepted types: %q", reasons["notes.txt"])
	}
	if !strings.Contains(strings.ToLower(reasons["fake.epub"]), "zip") {
		t.Errorf("content reason should say it is not a ZIP archive: %q", reasons["fake.epub"])
	}
	// Rejected parts are not written to the batch folder.
	entries, _ := os.ReadDir(e.im.batchDir(b.ID))
	var names []string
	for _, en := range entries {
		names = append(names, en.Name())
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"00001.epub", manifestName}) {
		t.Fatalf("batch folder holds %v", names)
	}
	if b.JobParams().Files != 4 {
		t.Fatalf("job params count every part: %+v", b.JobParams())
	}

	r := e.run(t, b)
	if len(r.Imported) != 1 || len(r.Failed) != 3 {
		t.Fatalf("result %+v", r)
	}
	for _, f := range r.Failed {
		if f.Error != reasons[f.File] {
			t.Errorf("job result for %s: %q, staged reason %q", f.File, f.Error, reasons[f.File])
		}
	}
}

// Upload file names lose every path part, with / or \ separators.
func TestCleanUploadName(t *testing.T) {
	for in, want := range map[string]string{
		"Dune.epub":                      "Dune.epub",
		"books/sci-fi/Dune.epub":         "Dune.epub",
		"/abs/path/Dune.epub":            "Dune.epub",
		`C:\Users\someone\Dune.epub`:     "Dune.epub",
		"../../etc/evil.epub":            "evil.epub",
		`..\..\evil.epub`:                "evil.epub",
		`mixed/..\../evil.epub`:          "evil.epub",
		"":                               "unnamed",
		".":                              "unnamed",
		"/":                              "unnamed",
		`\`:                              "unnamed",
		"Name with spaces (2nd ed).epub": "Name with spaces (2nd ed).epub",
	} {
		if got := cleanUploadName(in); got != want {
			t.Errorf("cleanUploadName(%q) = %q, want %q", in, got, want)
		}
	}
}

// A cleaned upload name is a plain file name: never "." or ".." or empty.
func TestCleanUploadNameDotDot(t *testing.T) {
	for _, in := range []string{"..", "../", `..\`, "a/..", `a\..`} {
		got := cleanUploadName(in)
		if got == "" || got == "." || got == ".." || strings.ContainsAny(got, `/\`) {
			t.Errorf("cleanUploadName(%q) = %q, want a plain file name", in, got)
		}
	}
}

// Hostile upload names cannot write outside incoming/<batch>/; the staged
// files keep their cleaned names and the batch loads back from its manifest.
func TestStageKeepsFilesInBatch(t *testing.T) {
	e := newEnv(t)
	b := e.stage(t, "",
		upload{"../../escape.epub", dune("1")},
		upload{`..\..\win.epub`, dune("2")},
		upload{"/abs/root.epub", dune("3")},
		upload{"sub/dir/nested.epub", dune("4")},
	)
	var names []string
	for _, f := range b.Files {
		names = append(names, f.Name)
		if f.Path != filepath.Base(f.Path) || strings.ContainsAny(f.Path, `/\`) || f.Path == ".." {
			t.Errorf("staged path %q is not a plain name", f.Path)
		}
	}
	if !slices.Equal(names, []string{"escape.epub", "win.epub", "root.epub", "nested.epub"}) {
		t.Fatalf("names %v", names)
	}
	batch := e.im.batchDir(b.ID)
	err := filepath.WalkDir(e.paths.Root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.HasPrefix(filepath.Base(p), "bookserver.db") {
			return nil
		}
		if filepath.Dir(p) != batch {
			t.Errorf("file written outside the batch folder: %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Nothing next to the data folder either.
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.paths.Root), "escape.epub")); !os.IsNotExist(err) {
		t.Fatal("escape.epub written next to the data folder")
	}
	got, err := e.im.loadBatch(b.ID)
	if err != nil || len(got.Files) != 4 || got.Files[2].SHA256 != b.Files[2].SHA256 || got.Duplicates != DuplicatesReview {
		t.Fatalf("manifest: %+v %v", got, err)
	}
	// A batch id with path parts is refused.
	for _, id := range []string{"", "../" + b.ID, "a/b", `..\x`} {
		if _, err := e.im.loadBatch(id); err == nil {
			t.Errorf("loadBatch(%q) accepted", id)
		}
	}
}

// Staging records each file's size and SHA-256; unknown duplicates modes mean review.
func TestStageHashesFiles(t *testing.T) {
	e := newEnv(t)
	data := dune("hash")
	b := e.stage(t, "bogus", upload{"Dune.epub", data})
	if b.Duplicates != DuplicatesReview {
		t.Fatalf("duplicates mode %q", b.Duplicates)
	}
	if len(b.Files) != 1 || b.Files[0].Size != int64(len(data)) || b.Files[0].SHA256 != sha256Hex(data) {
		t.Fatalf("staged %+v", b.Files)
	}
	onDisk, err := os.ReadFile(e.im.incomingPath(b, b.Files[0]))
	if err != nil || !bytes.Equal(onDisk, data) {
		t.Fatalf("staged bytes differ: %v", err)
	}
	if a := e.stage(t, DuplicatesAdd, upload{"x.epub", dune("x")}); a.Duplicates != DuplicatesAdd {
		t.Fatalf("add mode lost: %q", a.Duplicates)
	}
}

// A broken upload stream fails and leaves nothing behind.
func TestStageBrokenUploadLeavesNothing(t *testing.T) {
	e := newEnv(t)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	w, _ := mw.CreateFormFile("files", "Dune.epub")
	w.Write(dune("cut"))
	mw.Close()
	cut := body.Bytes()[:body.Len()/2] // the connection dropped half way
	_, err := e.im.Stage(context.Background(), multipart.NewReader(bytes.NewReader(cut), mw.Boundary()), "")
	if err == nil {
		t.Fatal("truncated upload accepted")
	}
	if left, _ := os.ReadDir(e.paths.Incoming); len(left) != 0 {
		t.Fatalf("incoming keeps %d entries after a failed upload", len(left))
	}
}

// A staged file that disappeared before the job ran fails with a reason;
// a job whose batch is gone fails as a whole.
func TestRunWithMissingFiles(t *testing.T) {
	e := setup(t)
	b := e.stage(t, "", upload{"Dune.epub", dune("gone")}, upload{"Other.epub", epubtest.Make(epubtest.Book{Title: "Other", Authors: []string{"Some One"}})})
	if err := os.Remove(e.im.incomingPath(b, b.Files[0])); err != nil {
		t.Fatal(err)
	}
	r := e.run(t, b)
	if len(r.Imported) != 1 || r.Imported[0].Title != "Other" || len(r.Failed) != 1 || r.Failed[0].File != "Dune.epub" ||
		!strings.Contains(r.Failed[0].Error, "gone") {
		t.Fatalf("result %+v", r)
	}

	j, err := e.jm.Enqueue(context.Background(), KindImport, "", JobParams{Batch: "nope", Files: 1})
	if err != nil {
		t.Fatal(err)
	}
	j = waitJob(t, e, j.ID)
	if j.Status != "failed" || !strings.Contains(j.Error.String, "gone") {
		t.Fatalf("job without its batch: %s %q", j.Status, j.Error.String)
	}
}

// The same broken file twice in one upload: both fail, the second as a copy of the first.
func TestSameBrokenFileTwice(t *testing.T) {
	e := setup(t)
	broken := []byte("PK\x03\x04 not really a zip")
	r := e.importFiles(t, "", upload{"a.epub", broken}, upload{"b.epub", broken})
	if len(r.Imported) != 0 || len(r.Failed) != 2 || r.Failed[0].File != "a.epub" || r.Failed[1].File != "b.epub" {
		t.Fatalf("result %+v", r)
	}
	if r.Failed[1].Error == "" || r.Failed[0].Error == "" {
		t.Fatalf("missing reasons: %+v", r.Failed)
	}
}

// Two uploads of the same new book imported at once add it only once.
func TestConcurrentUploadsOfSameFile(t *testing.T) {
	e := setup(t)
	data := dune("race")
	b1 := e.stage(t, "", upload{"one.epub", data})
	b2 := e.stage(t, "", upload{"two.epub", data})
	j1, err := e.jm.Enqueue(context.Background(), KindImport, "", b1.JobParams())
	if err != nil {
		t.Fatal(err)
	}
	j2, err := e.jm.Enqueue(context.Background(), KindImport, "", b2.JobParams())
	if err != nil {
		t.Fatal(err)
	}
	j1, j2 = waitJob(t, e, j1.ID), waitJob(t, e, j2.ID)
	if j1.Status != "done" || j2.Status != "done" {
		t.Fatalf("jobs %s %s", j1.Status, j2.Status)
	}
	var n int
	if err := e.st.R.QueryRow(`SELECT COUNT(*) FROM book_files WHERE sha256 = ?`, sha256Hex(data)).Scan(&n); err != nil || n != 1 {
		t.Fatalf("book files with that hash: %d %v", n, err)
	}
	var books int
	e.st.R.QueryRow(`SELECT COUNT(*) FROM books`).Scan(&books)
	if books != 1 {
		t.Fatalf("%d books", books)
	}
}

// Browsers send a double quote in a file name as %22 (and line breaks as
// %0D/%0A); the name shown and used as fallback title has the quote back.
func TestCleanUploadNameUndoesBrowserEscapes(t *testing.T) {
	for in, want := range map[string]string{
		`The %22Best%22 Book.epub`: `The "Best" Book.epub`,
		`two%0D%0Alines.epub`:      `twolines.epub`,
		`100%25 real.epub`:         `100%25 real.epub`, // other sequences are not escapes
		`%22../x%22.epub`:          `x".epub`,
	} {
		if got := cleanUploadName(in); got != want {
			t.Errorf("cleanUploadName(%q) = %q, want %q", in, got, want)
		}
	}
}

// A file over the size limit is refused and leaves nothing behind; one just
// at the limit is taken.
func TestUploadSizeLimit(t *testing.T) {
	e := newEnv(t)
	big := epubtest.Make(epubtest.Book{Title: "Big", Cover: epubtest.JPEG(300, 450, color.RGBA{1, 2, 3, 255})})
	small := epubtest.Make(epubtest.Book{Title: "Small"})
	if len(big) <= len(small) {
		t.Fatalf("sizes %d and %d", len(big), len(small))
	}
	e.im.MaxFileSize = int64(len(small))
	b := e.stage(t, "", upload{"big.epub", big}, upload{"small.epub", small})
	if len(b.Files) != 1 || b.Files[0].Name != "small.epub" || b.Files[0].Size != int64(len(small)) {
		t.Errorf("taken: %+v, want only small.epub", b.Files)
	}
	if len(b.Rejected) != 1 || b.Rejected[0].File != "big.epub" || !strings.Contains(b.Rejected[0].Error, "larger than") {
		t.Errorf("refused: %+v, want big.epub", b.Rejected)
	}
	var kept []string
	err := filepath.WalkDir(e.paths.Root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".epub") {
			kept = append(kept, filepath.Base(p))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 {
		t.Errorf("files kept: %v, want one", kept)
	}
}
