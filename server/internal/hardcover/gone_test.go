package hardcover

import (
	"context"
	"slices"
	"testing"
	"time"

	"bookserver/internal/review"
	"bookserver/internal/store/dbq"
)

// Books whose Hardcover record was merged into another one or deleted.

func goneFixture(t *testing.T) (*fixture, *review.Queue) {
	t.Helper()
	f, q, _ := reviewFixture(t)
	q.Register(GoneKind, f.svc.GoneQueueKind())
	f.addBook(t, 1, "A Wizard of Earthsea", "Ursula K. Le Guin", "")
	f.link(t, 1, earthsea)
	return f, q
}

// setGone makes Hardcover answer that a book was merged into another one
// (0: deleted); no ids: all are there.
func (m *mockHardcover) setGone(gone map[int64]int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gone = gone
}

func (f *fixture) questions(t *testing.T) []dbq.ReviewItem {
	t.Helper()
	items, err := f.st.RQ.ListReviewItemsByKind(context.Background(), dbq.ListReviewItemsByKindParams{Kinds: []string{GoneKind}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func (f *fixture) question(t *testing.T, book int64, reason string) dbq.ReviewItem {
	t.Helper()
	items := f.questions(t)
	if len(items) != 1 || items[0].BookID != book || items[0].Reason != reason {
		t.Fatalf("questions %+v, want one about book %d (%s)", items, book, reason)
	}
	return items[0]
}

func (f *fixture) linkOf(t *testing.T, id int64) (hc int64) {
	t.Helper()
	if err := f.st.R.QueryRow(`SELECT COALESCE(hardcover_id, 0) FROM books WHERE id = ?`, id).Scan(&hc); err != nil {
		t.Fatal(err)
	}
	return hc
}

// missingLonger makes the records missing now missing for long enough.
func (f *fixture) missingLonger(t *testing.T) {
	t.Helper()
	if _, err := f.st.W.Exec(`UPDATE hc_books SET missing_since = ? WHERE missing_since IS NOT NULL`, now().Add(-missingFor-time.Minute)); err != nil {
		t.Fatal(err)
	}
}

func TestMergedRecordSuggestsItsReplacement(t *testing.T) {
	f, q := goneFixture(t)
	ctx := context.Background()
	f.addBook(t, 2, "A Wizard of Earthsea", "Ursula K. Le Guin", "") // another edition
	f.link(t, 2, earthsea)
	was := f.shown(t, 1)
	f.mock.setGone(map[int64]int64{earthsea: atuan})
	// What the merged record still says does not matter any more.
	f.mock.change(t, earthsea, `"pages":183,"description":"Ged's story."`, `"pages":null,"description":null`)
	for range 2 {
		f.fullRefresh(t)
		f.question(t, 1, ReasonMerged)
	}
	f.applyAll(t)
	if s := f.shown(t, 1); s != was {
		t.Errorf("the book changed: %+v, was %+v", s, was)
	}
	m, err := f.svc.Match(ctx, 1)
	if err != nil || len(m.Candidates) != 1 || m.Candidates[0].Book.ID != atuan || m.Candidates[0].Score != 1 || m.State != "confirmed" {
		t.Fatalf("suggested: %+v %v", m, err)
	}

	item := f.question(t, 1, ReasonMerged)
	for _, bad := range []*int64{nil, ptr[int64](0), ptr[int64](earthsea)} {
		if _, err := q.Resolve(ctx, item.ID, ActionLink, bad); err == nil {
			t.Error("linked without another book")
		}
	}
	if _, err := q.Resolve(ctx, item.ID, ActionLink, ptr[int64](atuan)); err != nil {
		t.Fatal(err)
	}
	f.idle(t)
	f.fullRefresh(t)
	for id := int64(1); id <= 2; id++ {
		if f.linkOf(t, id) != atuan || f.shown(t, id).title != "The Tombs of Atuan" {
			t.Errorf("book %d: linked to %d, %+v", id, f.linkOf(t, id), f.shown(t, id))
		}
	}
	if left := f.questions(t); len(left) != 0 {
		t.Errorf("questions left: %+v", left)
	}
}

func TestDeletedRecordKeepsTheBook(t *testing.T) {
	f, q := goneFixture(t)
	ctx := context.Background()
	was := f.shown(t, 1)
	f.mock.setGone(map[int64]int64{earthsea: 0})
	for range 2 { // one after the other: not missing for long yet
		f.fullRefresh(t)
		if items := f.questions(t); len(items) != 0 {
			t.Fatalf("asked too early: %+v", items)
		}
	}
	f.missingLonger(t)
	f.fullRefresh(t)
	item := f.question(t, 1, ReasonDeleted)
	f.applyAll(t)
	if s := f.shown(t, 1); s != was {
		t.Errorf("the book changed: %+v, was %+v", s, was)
	}
	m, err := f.svc.Match(ctx, 1)
	if err != nil || len(m.Candidates) == 0 || slices.ContainsFunc(m.Candidates, func(c CandidateView) bool { return c.Book.ID == earthsea }) {
		t.Errorf("suggested: %+v %v", m.Candidates, err)
	}

	if _, err := q.Resolve(ctx, item.ID, ActionKeep, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.fullRefresh(t)
		if items := f.questions(t); len(items) != 0 {
			t.Fatalf("asked again although kept: %+v", items)
		}
	}
	if f.linkOf(t, 1) != earthsea || f.shown(t, 1) != was {
		t.Errorf("kept: linked to %d, %+v", f.linkOf(t, 1), f.shown(t, 1))
	}
	// Another link that goes the same way is a new question.
	f.link(t, 1, atuan)
	f.mock.setGone(map[int64]int64{atuan: earthsea})
	f.fullRefresh(t)
	f.question(t, 1, ReasonMerged)
}

// A failed answer, one with an error in it and one without any of the books
// say nothing about a deletion.
func TestABadAnswerIsNoDeletion(t *testing.T) {
	f, _ := goneFixture(t)
	f.addBook(t, 2, "The Tombs of Atuan", "Ursula K. Le Guin", "")
	f.link(t, 2, atuan)
	for _, answer := range []string{
		`{"data":{"books":[]}}`,
		`{"data":{"books":[{"id":37746,"canonical_id":null}]},"errors":[{"message":"timeout"}]}`,
		`<html>Bad gateway</html>`,
	} {
		f.mock.mu.Lock()
		f.mock.linksAnswer = answer
		f.mock.mu.Unlock()
		f.fullRefresh(t)
		var missing int
		if err := f.st.R.QueryRow(`SELECT count(*) FROM hc_books WHERE missing_since IS NOT NULL OR gone = 1`).Scan(&missing); err != nil || missing != 0 {
			t.Errorf("%s: %d books missing (%v)", answer, missing, err)
		}
	}
}

// A record that is back takes its question along.
func TestRecordIsBack(t *testing.T) {
	f, _ := goneFixture(t)
	f.mock.setGone(map[int64]int64{earthsea: 0})
	f.fullRefresh(t)
	f.missingLonger(t)
	f.fullRefresh(t)
	f.question(t, 1, ReasonDeleted)
	f.mock.setGone(nil)
	f.fullRefresh(t)
	if items := f.questions(t); len(items) != 0 {
		t.Fatalf("still asked: %+v", items)
	}
	// Missing again starts over.
	f.mock.setGone(map[int64]int64{earthsea: 0})
	f.fullRefresh(t)
	if items := f.questions(t); len(items) != 0 {
		t.Fatalf("asked after one answer: %+v", items)
	}
}

// Before 2026-12-22 a record Hardcover no longer had lost its title in the
// cache. That stand-in never becomes the title of a book.
func TestPlaceholderIsNoTitle(t *testing.T) {
	f, _ := goneFixture(t)
	if _, err := f.st.W.Exec(`UPDATE hc_books SET title = ?, gone = 1 WHERE id = ?`, placeholderTitle(earthsea), earthsea); err != nil {
		t.Fatal(err)
	}
	f.applyAll(t)
	if s := f.shown(t, 1).title; s != "A Wizard of Earthsea" {
		t.Fatalf("title %q", s)
	}
}

// Nothing is sent to a record that is gone; what changed here meanwhile goes
// out when it is back.
func TestNoSyncWithAGoneRecord(t *testing.T) {
	for name, gone := range map[string]string{"merged": `canonical_id = 200`, "missing": `missing_since = '2026-12-22 10:00:00+00:00'`} {
		t.Run(name, func(t *testing.T) {
			f := newSyncFixture(t)
			f.linked(t, 1, 100, 200)
			execSQL(t, f.st, `UPDATE hc_books SET `+gone+` WHERE id = 100`)
			f.setLocal(t, 1, libState{status: "read", progress: ptr(1.0), finished: noon(5)}, now())
			f.drain(t)
			if n := f.mutations(); n != 0 {
				t.Fatalf("%d changes sent", n)
			}
			if _, _, msg, waits := f.queueRow(t, 1); waits {
				t.Fatalf("still tried: %s", msg)
			}
			if err := f.svc.checkLinks(context.Background()); err != nil { // the fake has it
				t.Fatal(err)
			}
			f.drain(t)
			if ub := f.remote(100); ub == nil || ub.Status != 3 {
				t.Fatalf("after it is back: %+v", ub)
			}
		})
	}
}
