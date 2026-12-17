package highlights

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// koboDB writes a small KoboReader.sqlite with the given schema and rows.
func koboDB(t *testing.T, schema string, rows ...[]any) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "KoboReader.sqlite")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if _, err := db.Exec(r[0].(string), r[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

const koboSchema = `
CREATE TABLE content (ContentID TEXT PRIMARY KEY, Title TEXT);
CREATE TABLE Bookmark (BookmarkID TEXT PRIMARY KEY, VolumeID TEXT, ContentID TEXT,
	StartContainerPath TEXT, StartOffset INTEGER, EndContainerPath TEXT, EndOffset INTEGER,
	Text TEXT, Annotation TEXT, DateCreated TEXT, DateModified TEXT, ChapterProgress REAL,
	Type TEXT, Hidden TEXT, Color INTEGER);`

const insBM = `INSERT INTO Bookmark (BookmarkID, VolumeID, ContentID, StartContainerPath, StartOffset, Text, Annotation,
	DateCreated, DateModified, ChapterProgress, Type, Hidden, Color) VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?)`

// ImportKoboDB reads a Kobo's database: books matched by our id or a unique title, hidden rows and unknown books skipped, kinds and times kept; a second import adds nothing.
func TestImportKoboDB(t *testing.T) {
	e := hlSetup(t)
	ctx := context.Background()
	now := time.Now().UTC()
	e.st.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES
		(3, 'u3', 'Gamma', 'Gamma', ?1, ?1), (4, 'u4', 'gamma', 'gamma', ?1, ?1)`, now)
	side := "file:///mnt/onboard/beta.epub"
	p := koboDB(t, koboSchema,
		[]any{`INSERT INTO content VALUES ('u1!OEBPS!ch1.xhtml', 'Chapter One'), (?, 'Beta'),
			('file:///mnt/onboard/x.epub', 'Nowhere'), ('file:///mnt/onboard/g.epub', 'Gamma')`, side},
		[]any{insBM, "bm1", "u1", "u1!OEBPS!ch1.xhtml", "span#kobo\\.1\\.1", "Alpha quote", nil,
			"2025-03-01T10:00:00.000", "2025-03-02T10:00:00.000", 0.3, "highlight", "false", 2},
		[]any{insBM, "bm2", "u1", "u1!OEBPS!ch1.xhtml", "", "noted words", "my thought",
			"2025-03-03T10:00:00.000", nil, nil, "note", nil, nil},
		[]any{insBM, "bm3", "u1", "u1!OEBPS!ch1.xhtml", "", "", nil, "2025-03-04T10:00:00.000", nil, nil, "dogear", nil, nil},
		[]any{insBM, "bm4", "u1", "u1!OEBPS!ch1.xhtml", "", "hidden one", nil, "2025-03-04T10:00:00.000", nil, nil, "highlight", "true", nil},
		[]any{insBM, "bm5", side, side + "#(2)OEBPS/c2.xhtml", "", "Beta line", nil, "2025-04-01T08:00:00.000", nil, nil, "highlight", nil, nil},
		[]any{insBM, "bm6", "file:///mnt/onboard/x.epub", "", "", "lost 1", nil, "2025-04-01T08:00:00.000", nil, nil, "highlight", nil, nil},
		[]any{insBM, "bm7", "file:///mnt/onboard/x.epub", "", "", "lost 2", nil, "2025-04-01T08:00:00.000", nil, nil, "highlight", nil, nil},
		[]any{insBM, "bm8", "file:///mnt/onboard/g.epub", "", "", "two Gammas", nil, "2025-04-01T08:00:00.000", nil, nil, "highlight", nil, nil},
	)

	res, err := e.s.ImportKoboDB(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if res != (ImportResult{Imported: 4, Books: 2, Skipped: 4, UnmatchedBooks: 2}) {
		t.Fatalf("result %+v, want 4 imported from 2 books, 4 skipped (1 hidden, 3 of 2 unknown books)", res)
	}
	bm1 := e.mustRow(t, "bm1")
	if bm1.BookID != 1 || bm1.Kind != "highlight" || bm1.Text != "Alpha quote" || bm1.File.String != "OEBPS/ch1.xhtml" || bm1.Device.Valid {
		t.Errorf("bm1 %+v", bm1)
	}
	if !bm1.Created.Equal(time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC)) || !bm1.Modified.Equal(time.Date(2025, 3, 2, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("bm1 times: created %v modified %v", bm1.Created, bm1.Modified)
	}
	h, _ := e.s.Get(ctx, bm1.ID)
	if h.ChapterTitle == nil || *h.ChapterTitle != "Chapter One" || h.Color == nil || *h.Color != "2" {
		t.Errorf("bm1 chapter %v colour %v", h.ChapterTitle, h.Color)
	}
	if bm2 := e.mustRow(t, "bm2"); bm2.Kind != "note" || bm2.Note.String != "my thought" || bm2.Text != "noted words" {
		t.Errorf("bm2 %+v", bm2)
	}
	if bm3 := e.mustRow(t, "bm3"); bm3.Kind != "bookmark" {
		t.Errorf("bm3 %+v", bm3)
	}
	if bm5 := e.mustRow(t, "bm5"); bm5.BookID != 2 || bm5.File.String != "OEBPS/c2.xhtml" {
		t.Errorf("bm5 (matched by title) %+v", bm5)
	}
	for _, k := range []string{"bm4", "bm6", "bm7", "bm8"} {
		if _, ok := e.row(t, k); ok {
			t.Errorf("%s imported", k)
		}
	}

	again, err := e.s.ImportKoboDB(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if again.Imported != 0 || again.Books != 0 || again.UnmatchedBooks != 2 || e.count(t) != 4 {
		t.Errorf("second import %+v, %d rows", again, e.count(t))
	}
}

// Older Kobo databases lack optional columns; the required ones are enough.
func TestImportKoboDBMinimal(t *testing.T) {
	e := hlSetup(t)
	p := koboDB(t, `CREATE TABLE content (ContentID TEXT, Title TEXT);
		CREATE TABLE Bookmark (BookmarkID TEXT, VolumeID TEXT, ContentID TEXT, Text TEXT);`,
		[]any{`INSERT INTO Bookmark VALUES ('m1', 'u2', 'u2!OEBPS!a.xhtml', 'Just text')`})
	res, err := e.s.ImportKoboDB(context.Background(), p)
	if err != nil || res.Imported != 1 || res.Books != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if r := e.mustRow(t, "m1"); r.Kind != "highlight" || r.BookID != 2 || r.Text != "Just text" {
		t.Errorf("%+v", r)
	}
}

// A file that is not a Kobo database is refused with ErrNotKoboDB.
func TestImportKoboDBRejects(t *testing.T) {
	e := hlSetup(t)
	other := koboDB(t, `CREATE TABLE notes (id INTEGER, body TEXT);`)
	noVolume := koboDB(t, `CREATE TABLE content (ContentID TEXT, Title TEXT); CREATE TABLE Bookmark (BookmarkID TEXT, Text TEXT);`)
	text := filepath.Join(t.TempDir(), "notes.sqlite")
	if err := os.WriteFile(text, []byte("these are not the pages you are looking for, just plain text in a file"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{"other database": other, "no VolumeID": noVolume, "text file": text} {
		if _, err := e.s.ImportKoboDB(context.Background(), p); !errors.Is(err, ErrNotKoboDB) {
			t.Errorf("%s: %v, want ErrNotKoboDB", name, err)
		}
	}
	if e.count(t) != 0 {
		t.Errorf("rows were added")
	}
}

// chapterFile gets the chapter path out of both Kobo ContentID forms.
func TestChapterFile(t *testing.T) {
	for _, c := range []struct{ volume, content, want string }{
		{"u1", "u1!OEBPS!ch1.xhtml", "OEBPS/ch1.xhtml"},
		{"file:///mnt/onboard/b.kepub.epub", "file:///mnt/onboard/b.kepub.epub#(3)OEBPS/ch1.xhtml", "OEBPS/ch1.xhtml"},
		{"u1", "", ""},
	} {
		if got := chapterFile(c.volume, c.content); got != c.want {
			t.Errorf("chapterFile(%q, %q) = %q, want %q", c.volume, c.content, got, c.want)
		}
	}
}

// parseKoboTime reads the Kobo's date forms as UTC and gives zero for anything else.
func TestParseKoboTime(t *testing.T) {
	want := time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC)
	for in, w := range map[string]time.Time{
		"2025-03-01T10:00:00.000":     want,
		"2025-03-01T10:00:00Z":        want,
		"2025-03-01T10:00:00":         want,
		"2025-03-01 10:00:00.000":     want,
		"2025-03-01 10:00:00":         want,
		"2025-03-01T11:00:00.5+01:00": want.Add(500 * time.Millisecond),
		"":                            {},
		"yesterday":                   {},
	} {
		got := parseKoboTime(in)
		if !got.Equal(w) || (!got.IsZero() && got.Location() != time.UTC) {
			t.Errorf("parseKoboTime(%q) = %v, want %v", in, got, w)
		}
	}
}
