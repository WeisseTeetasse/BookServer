package importer

import (
	"database/sql"
	"testing"
	"time"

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
