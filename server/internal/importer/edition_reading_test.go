package importer

import (
	"database/sql"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bookserver/internal/epub/epubtest"
	"bookserver/internal/store"
)

// Merging two editions keeps the newer reading state whole (status, stars,
// progress and dates), whichever copy has it, and never adds reading time.
// The times are written the way the server writes them: SQLite's own date
// functions cannot read those.
func TestMergeKeepsNewerReading(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	day := func(n int) time.Time { return now.AddDate(0, 0, -n) }
	type state struct {
		status            string
		rating, progress  sql.NullFloat64
		started, finished sql.NullTime
		updated           time.Time
	}
	at := func(n int) sql.NullTime { return sql.NullTime{Time: day(n), Valid: true} }
	num := func(f float64) sql.NullFloat64 { return sql.NullFloat64{Float64: f, Valid: true} }
	read := func(updated int) *state {
		return &state{"read", num(4.5), num(1), at(40), at(30), day(updated)}
	}
	reading := func(updated int) *state {
		return &state{"reading", sql.NullFloat64{}, num(0.2), at(20), sql.NullTime{}, day(updated)}
	}
	for _, c := range []struct {
		name     string
		old, new *state
		wantNew  bool
		sqlDate  bool // the kept copy's time in SQLite's own format
	}{
		{name: "new copy newer", old: reading(10), new: read(1), wantNew: true},
		{name: "new copy older", old: read(1), new: reading(10)},
		{name: "same time", old: read(5), new: reading(5)},
		{name: "mixed date formats", old: reading(10), new: read(1), wantNew: true, sqlDate: true},
		{name: "mixed date formats, new copy older", old: read(1), new: reading(10), sqlDate: true},
		{name: "only the new copy has one", new: read(3), wantNew: true},
		{name: "only the kept copy has one", old: read(3)},
	} {
		for _, act := range []string{ActionKeepOld, ActionReplaceOld} {
			t.Run(c.name+"/"+act, func(t *testing.T) {
				e := setup(t)
				ctx := t.Context()
				old := e.importFiles(t, "", upload{"Dune.epub", dune("a")}).Imported[0].BookID
				n := e.importFiles(t, "", upload{"b.epub", dune("b")}).Imported[0]
				put := func(id int64, s *state) {
					if s == nil {
						return
					}
					if _, err := e.st.W.Exec(`INSERT INTO reading_states(book_id,status,rating,progress,started_at,finished_at,updated_at)
						VALUES(?,?,?,?,?,?,?)`, id, s.status, s.rating, s.progress, s.started, s.finished, s.updated); err != nil {
						t.Fatal(err)
					}
				}
				put(old, c.old)
				put(n.BookID, c.new)
				if c.sqlDate {
					if _, err := e.st.W.Exec("UPDATE reading_states SET updated_at=? WHERE book_id=?", c.old.updated.Format(time.DateTime), old); err != nil {
						t.Fatal(err)
					}
				}
				steps := func() (n int) {
					if err := e.st.R.QueryRow("SELECT count(*) FROM reading_log WHERE book_id=?", old).Scan(&n); err != nil {
						t.Fatal(err)
					}
					return n
				}
				before := steps()
				if _, err := e.rq.Resolve(ctx, n.ReviewItemID, act, nil); err != nil {
					t.Fatal(err)
				}
				want := c.old
				if c.wantNew {
					want = c.new
				}
				var got state
				if err := e.st.R.QueryRow("SELECT status,rating,progress,started_at,finished_at,updated_at FROM reading_states WHERE book_id=?", old).
					Scan(&got.status, &got.rating, &got.progress, &got.started, &got.finished, &got.updated); err != nil {
					t.Fatal(err)
				}
				same := func(a, b sql.NullTime) bool { return a.Valid == b.Valid && a.Time.Equal(b.Time) }
				if got.status != want.status || got.rating != want.rating || got.progress != want.progress ||
					!same(got.started, want.started) || !same(got.finished, want.finished) || !got.updated.Equal(want.updated) {
					t.Errorf("reading state\n got %+v\nwant %+v", got, *want)
				}
				if after := steps(); after != before {
					t.Errorf("the merge added %d reading step(s)", after-before)
				}
			})
		}
	}
}

// The same through the normal way a state changes.
func TestMergeKeepsNewerReadingUpdate(t *testing.T) {
	read, reading, stars := "read", "reading", 4.5
	e := setup(t)
	ctx := t.Context()
	old := e.importFiles(t, "", upload{"Dune.epub", dune("a")}).Imported[0].BookID
	n := e.importFiles(t, "", upload{"b.epub", dune("b")}).Imported[0]
	now := time.Now().UTC()
	if err := e.st.UpdateReadingState(ctx, old, store.ReadingUpdate{Status: &reading}, now.Add(-240*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := e.st.UpdateReadingState(ctx, n.BookID, store.ReadingUpdate{Status: &read, Rating: &stars}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.rq.Resolve(ctx, n.ReviewItemID, ActionKeepOld, nil); err != nil {
		t.Fatal(err)
	}
	var st string
	var r *float64
	if err := e.st.R.QueryRow("SELECT status, rating FROM reading_states WHERE book_id=?", old).Scan(&st, &r); err != nil {
		t.Fatal(err)
	}
	if st != read || r == nil || *r != stars {
		t.Errorf("status %q rating %v, want read and 4.5", st, r)
	}
}

// "Keep the new edition" that fails, before or after the new cover was put in
// place, leaves everything as it was: the old cover pictures and file, the new
// copy and its question, and no leftover folders.
func TestReplaceOldFailedChangesNothing(t *testing.T) {
	for name, failing := range map[string]string{
		"before the new cover is in place": "UPDATE OF title ON books",
		"after the new cover is in place":  "DELETE ON books", // the last step
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			old := e.importFiles(t, "", upload{"Dune.epub", dune("a")}).Imported[0].BookID
			n := e.importFiles(t, "", upload{"b.epub", epubtest.Make(epubtest.Book{
				Title: "Dune", Authors: []string{"Frank Herbert"}, ISBN: "9780441172719",
				Cover: epubtest.JPEG(300, 450, color.RGBA{0, 200, 0, 255}), Extra: "b",
			})}).Imported[0]
			var oldUUID, oldFile string
			if err := e.st.R.QueryRow("SELECT uuid, path FROM books JOIN book_files ON book_id=books.id AND format='epub' WHERE books.id=?", old).
				Scan(&oldUUID, &oldFile); err != nil {
				t.Fatal(err)
			}
			files := func() map[string]string {
				t.Helper()
				got := map[string]string{}
				for _, path := range []string{e.paths.CoverPath(oldUUID, "full"), e.paths.CoverPath(oldUUID, "thumb"), filepath.Join(e.paths.Root, oldFile)} {
					data, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					got[path] = string(data)
				}
				return got
			}
			before := files()
			if _, err := e.st.W.Exec("CREATE TRIGGER test_fail BEFORE " + failing + " BEGIN SELECT RAISE(ABORT, 'test: disk full'); END"); err != nil {
				t.Fatal(err)
			}
			if _, err := e.rq.Resolve(t.Context(), n.ReviewItemID, ActionReplaceOld, nil); err == nil || !strings.Contains(err.Error(), "test: disk full") {
				t.Fatalf("resolve: %v, want the failure", err)
			}
			for path, data := range files() {
				if data != before[path] {
					t.Errorf("%s changed although the replacement failed", filepath.Base(path))
				}
			}
			e.noStagedCovers(t)
			var books, asked int
			if err := e.st.R.QueryRow("SELECT (SELECT count(*) FROM books), (SELECT count(*) FROM review_items WHERE id=?)", n.ReviewItemID).Scan(&books, &asked); err != nil {
				t.Fatal(err)
			}
			if books != 2 || asked != 1 {
				t.Errorf("%d books, question there %d; want both books and the question", books, asked)
			}
		})
	}
}

// noStagedCovers checks that replacing an edition left none of its working
// folders among the covers.
func (e *env) noStagedCovers(t *testing.T) {
	t.Helper()
	entries, err := os.ReadDir(e.paths.Covers)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range entries {
		if strings.HasPrefix(d.Name(), "edition-") {
			t.Errorf("left behind: %s", d.Name())
		}
	}
}
