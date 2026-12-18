package hardcover

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// The same book under another Hardcover record: the same title (articles,
// case, accents and series notes aside) by the same author; the most
// similar one when several fit; never the book itself; nothing for another
// title or another author.
func TestTwinOf(t *testing.T) {
	target := Book{ID: 600, Title: "The Lighthouse Keeper", Authors: []string{"Ada Example"}}
	shelf := []Book{
		{ID: 600, Title: "The Lighthouse Keeper", Authors: []string{"Ada Example"}}, // itself
		{ID: 501, Title: "The Lighthouse Keeper", Authors: []string{"Ben Sample"}},  // another author
		{ID: 502, Title: "The Lighthouse Keeper's Daughter", Authors: []string{"Ada Example"}},
		{ID: 500, Title: "Lighthouse Keeper (Coast Stories #1)", Authors: []string{"Example, Ada"}},
	}
	if twin, ok := twinOf(target, shelf); !ok || twin.ID != 500 {
		t.Fatalf("twin = %d %v, want 500", twin.ID, ok)
	}
	if _, ok := twinOf(target, shelf[:3]); ok {
		t.Fatal("another author or another title counted as the same book")
	}
	if _, ok := twinOf(Book{ID: 7, Title: "Untitled"}, []Book{{ID: 8, Title: "Untitled"}}); ok {
		t.Fatal("books without authors cannot be told apart: no twin")
	}
}

// A book that is not on the shelves while its twin is: nothing is added
// to Hardcover, every field is listed as skipped and says why.
func TestPlanSkipsTwin(t *testing.T) {
	r := row(kv{"status": "reading", "rating": "4"}, nil, nil)
	r.Twin = 500
	runPlanCases(t, []planCase{
		{"twin on the shelves: not added", r, nil,
			"status toHardcover ->reading skipped; rating toHardcover ->4 skipped"},
	})
	p := plan(r, func() SyncSettings { s := DefaultSyncSettings(); s.Enabled = true; return s }())
	if len(p.Changes) == 0 || p.Changes[0].Message == "" {
		t.Fatalf("no reason given: %+v", p.Changes)
	}
	// On the shelves itself: the twin does not matter.
	on := row(kv{"status": "read"}, kv{"status": "reading"}, kv{"status": "reading"})
	on.Twin = 500
	runPlanCases(t, []planCase{{"on the shelves: synced as usual", on, nil, "status toHardcover reading->read planned"}})
}

// twinFixture: book 1 "The Lighthouse Keeper" by Ada Example is linked to
// Hardcover record 600, while the owner has record 500 of the same book on
// the shelves (reading).
func twinFixture(t *testing.T) *syncFixture {
	t.Helper()
	f := newSyncFixture(t)
	now := time.Now().UTC()
	for _, q := range []string{
		`INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (1, 'u1', 'The Lighthouse Keeper', 'Lighthouse Keeper', ?1, ?1)`,
		`INSERT INTO authors (id, name, sort_name) VALUES (1, 'Ada Example', 'Example, Ada')`,
		`INSERT INTO book_authors (book_id, author_id) VALUES (1, 1)`,
		`INSERT INTO hc_books (id, title, authors, pages, fetched_at) VALUES (500, 'The Lighthouse Keeper', '["Ada Example"]', 200, ?1)`,
		`INSERT INTO hc_books (id, title, authors, pages, fetched_at) VALUES (600, 'The Lighthouse Keeper', '["Ada Example"]', 200, ?1)`,
		`UPDATE books SET hardcover_id = 600 WHERE id = 1`,
	} {
		if _, err := f.st.W.Exec(q, now); err != nil {
			t.Fatal(err)
		}
	}
	f.shelf.mu.Lock()
	ub := &fakeUB{ID: 77, BookID: 500}
	f.shelf.ubs[77] = ub
	f.shelf.setStatus(ub, 2)
	ub.At = now
	f.shelf.mu.Unlock()
	f.refresh(t)
	return f
}

// The sync does not add a second shelf entry for a book whose twin is on
// the shelves, and Duplicates lists it with both Hardcover records.
func TestDuplicateIsListedNotAdded(t *testing.T) {
	f := twinFixture(t)
	ctx := context.Background()
	f.drain(t)
	if n := f.shelf.calls["BookServerInsertUserBook"]; n != 0 {
		t.Fatalf("added to Hardcover %d times, want 0 (it is there under record 500)", n)
	}
	if f.remote(600) != nil {
		t.Fatal("a shelf entry for record 600 was created")
	}
	ds, err := f.svc.Duplicates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].BookID != 1 || ds[0].Linked.ID != 600 || ds[0].Shelved.ID != 500 || len(ds[0].Linked.LibraryBookIDs) != 1 {
		t.Fatalf("duplicates: %+v", ds)
	}
	// The sync log says why nothing was sent.
	log, err := f.svc.SyncLog(ctx, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range log {
		if e.BookID == 1 && e.Outcome == "skipped" && e.Message != "" {
			found = true
		}
	}
	if !found {
		t.Errorf("no skipped entry with a reason in the sync log: %+v", log)
	}
}

// Check again after the owner merged the records on Hardcover: the shelves
// are fetched, the book is matched again, links to the shelved record and
// is no longer a duplicate; its status syncs with the existing entry.
func TestRecheckAfterMerge(t *testing.T) {
	f := twinFixture(t)
	ctx := context.Background()
	// After the merge Hardcover only knows record 500.
	f.shelf.mu.Lock()
	f.shelf.search = []map[string]any{{"id": 500, "title": "The Lighthouse Keeper",
		"contributions": []any{map[string]any{"author": map[string]any{"name": "Ada Example"}}}, "users_count": 50}}
	f.shelf.mu.Unlock()

	j, err := f.svc.EnqueueRecheck(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go f.svc.Jobs.Run(runCtx)
	var done struct {
		Status string
		Result RecheckResult
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := f.st.RQ.GetJob(ctx, j.ID)
		if err == nil && (got.Status == "done" || got.Status == "failed") {
			done.Status = got.Status
			if got.Status != "done" {
				t.Fatalf("recheck failed: %s", got.Error.String)
			}
			_ = json.Unmarshal([]byte(got.Result.String), &done.Result)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("recheck did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if done.Result.Duplicate || done.Result.Linked != 500 {
		t.Fatalf("after the merge: %+v, want linked to 500, no duplicate", done.Result)
	}
	if ds, _ := f.svc.Duplicates(ctx); len(ds) != 0 {
		t.Fatalf("still listed: %+v", ds)
	}
	f.drain(t)
	if n := f.shelf.calls["BookServerInsertUserBook"]; n != 0 {
		t.Fatalf("added a shelf entry (%d), want the existing one used", n)
	}
	if st, _, _, _ := f.local(t, 1); st != "reading" {
		t.Fatalf("library status %q, want reading (from the shelf entry)", st)
	}
}

// Check again needs a known book and a token.
func TestRecheckRefusals(t *testing.T) {
	f := twinFixture(t)
	ctx := context.Background()
	if _, err := f.svc.EnqueueRecheck(ctx, 999); err == nil {
		t.Fatal("unknown book accepted")
	}
	f.svc.Client.SetToken("")
	if _, err := f.svc.EnqueueRecheck(ctx, 1); err != ErrNoToken {
		t.Fatalf("no token: %v", err)
	}
}
