package review

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
	"bookserver/internal/store/storetest"
)

type note struct {
	action string
	ids    []int64
}

type env struct {
	st *store.Store
	q  *Queue

	mu    sync.Mutex
	notes []note
}

func (e *env) notified() []note {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]note(nil), e.notes...)
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if _, err := st.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES
		(1, 'u1', 'Old', 'Old', ?1, ?1), (2, 'u2', 'New', 'New', ?1, ?1), (3, 'u3', 'Other', 'Other', ?1, ?1)`, at); err != nil {
		t.Fatal(err)
	}
	e := &env{st: st}
	e.q = &Queue{Store: st, Notify: func(action string, ids []int64) {
		e.mu.Lock()
		e.notes = append(e.notes, note{action, slices.Clone(ids)})
		e.mu.Unlock()
	}}
	return e
}

func (e *env) items(t *testing.T) []dbq.ReviewItem {
	t.Helper()
	items, err := e.st.RQ.ListReviewItems(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

// Register makes a kind's actions known, in the order given; Actions of an
// unknown kind is empty and callers cannot change the registered list.
func TestRegisterAndActions(t *testing.T) {
	e := setup(t)
	if got := e.q.Actions("duplicate"); len(got) != 0 {
		t.Fatalf("before register: %v", got)
	}
	e.q.Register("duplicate", Kind{Actions: []string{"keepOld", "replaceOld", "keepBoth"}})
	e.q.Register("hardcover.match", Kind{Actions: []string{"link", "noMatch"}})
	got := e.q.Actions("duplicate")
	if !slices.Equal(got, []string{"keepOld", "replaceOld", "keepBoth"}) {
		t.Fatalf("actions %v", got)
	}
	got[0] = "changed"
	if again := e.q.Actions("duplicate"); again[0] != "keepOld" {
		t.Fatalf("the registered list was changed through the copy: %v", again)
	}
	if got := e.q.Actions("hardcover.match"); !slices.Equal(got, []string{"link", "noMatch"}) {
		t.Fatalf("second kind: %v", got)
	}
	if got := e.q.Actions("nope"); len(got) != 0 {
		t.Fatalf("unknown kind: %v", got)
	}
}

// AddTx stores the item with the change that caused it (a rolled back
// transaction leaves no item); the same kind and book again updates the
// item; Added publishes "added" with the ids.
func TestAddTxAndAdded(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	var item dbq.ReviewItem
	err := e.st.InTx(ctx, func(q *dbq.Queries, _ *sql.Tx) error {
		var err error
		item, err = AddTx(ctx, q, Item{Kind: "duplicate", BookID: 2, OtherBookID: 1, Reason: "sameIsbn"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.notified()) != 0 {
		t.Fatal("AddTx published before Added")
	}
	e.q.Added(item.ID)
	if n := e.notified(); len(n) != 1 || n[0].action != "added" || !slices.Equal(n[0].ids, []int64{item.ID}) {
		t.Fatalf("notifications %+v", n)
	}
	items := e.items(t)
	if len(items) != 1 || items[0].Kind != "duplicate" || items[0].BookID != 2 || items[0].OtherBookID.Int64 != 1 ||
		items[0].Reason != "sameIsbn" || items[0].CreatedAt.IsZero() {
		t.Fatalf("items %+v", items)
	}

	// Same kind and book: the item is updated, not doubled.
	again, err := AddTx(ctx, e.st.WQ, Item{Kind: "duplicate", BookID: 2, OtherBookID: 3, Reason: "sameTitleAuthor"})
	if err != nil || again.ID != item.ID || again.OtherBookID.Int64 != 3 || again.Reason != "sameTitleAuthor" {
		t.Fatalf("re-add: %+v %v", again, err)
	}
	// Another kind for the same book is its own item; no other book is NULL.
	other, err := AddTx(ctx, e.st.WQ, Item{Kind: "hardcover.match", BookID: 2, Reason: "uncertain"})
	if err != nil || other.ID == item.ID || other.OtherBookID.Valid {
		t.Fatalf("other kind: %+v %v", other, err)
	}

	// Rolled back together with the change that caused it.
	boom := errors.New("import failed")
	err = e.st.InTx(ctx, func(q *dbq.Queries, _ *sql.Tx) error {
		if _, err := AddTx(ctx, q, Item{Kind: "duplicate", BookID: 3, OtherBookID: 1, Reason: "sameIsbn"}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if items := e.items(t); len(items) != 2 {
		t.Fatalf("a rolled back item was kept: %+v", items)
	}

	// Add on its own publishes at once.
	solo, err := e.q.Add(ctx, Item{Kind: "duplicate", BookID: 3, OtherBookID: 1, Reason: "sameIsbn"})
	if err != nil {
		t.Fatal(err)
	}
	if n := e.notified(); len(n) != 2 || n[1].action != "added" || !slices.Equal(n[1].ids, []int64{solo.ID}) {
		t.Fatalf("Add notifications %+v", n)
	}
	// An item must be about a book that exists.
	if _, err := e.q.Add(ctx, Item{Kind: "duplicate", BookID: 99}); err == nil {
		t.Fatal("item for a missing book accepted")
	}
	if n := e.notified(); len(n) != 2 {
		t.Fatalf("a failed Add published: %+v", n)
	}
}

// RemoveTx drops the kind's item for a book and returns its ids; Resolved
// publishes "resolved" with them; nothing to remove publishes nothing.
func TestRemove(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	a, _ := AddTx(ctx, e.st.WQ, Item{Kind: "duplicate", BookID: 2, OtherBookID: 1})
	b, _ := AddTx(ctx, e.st.WQ, Item{Kind: "hardcover.match", BookID: 2})
	var ids []int64
	err := e.st.InTx(ctx, func(q *dbq.Queries, _ *sql.Tx) error {
		var err error
		ids, err = RemoveTx(ctx, q, "duplicate", 2)
		return err
	})
	if err != nil || !slices.Equal(ids, []int64{a.ID}) {
		t.Fatalf("removed %v %v", ids, err)
	}
	e.q.Resolved(ids...)
	if n := e.notified(); len(n) != 1 || n[0].action != "resolved" || !slices.Equal(n[0].ids, []int64{a.ID}) {
		t.Fatalf("notifications %+v", n)
	}
	if items := e.items(t); len(items) != 1 || items[0].ID != b.ID {
		t.Fatalf("left %+v", items)
	}
	ids, err = RemoveTx(ctx, e.st.WQ, "duplicate", 2)
	if err != nil || len(ids) != 0 {
		t.Fatalf("removing again: %v %v", ids, err)
	}
	e.q.Resolved(ids...)
	if err := e.q.Remove(ctx, "duplicate", 3); err != nil {
		t.Fatal(err)
	}
	if n := e.notified(); len(n) != 1 {
		t.Fatalf("removing nothing published: %+v", n)
	}
	if err := e.q.Remove(ctx, "hardcover.match", 2); err != nil {
		t.Fatal(err)
	}
	if n := e.notified(); len(n) != 2 || !slices.Equal(n[1].ids, []int64{b.ID}) {
		t.Fatalf("Remove notifications %+v", n)
	}
	if items := e.items(t); len(items) != 0 {
		t.Fatalf("left %+v", items)
	}
}

type call struct {
	item   dbq.ReviewItem
	action string
	choice *int64
}

// Resolve carries out an allowed action: the kind's Resolve gets the item,
// action and choice; the item is deleted and "resolved" published. An
// unknown item, an unknown kind, an action the kind does not list, or a
// failing Resolve leave the item and publish nothing.
func TestResolve(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	var calls []call
	failNext := false
	e.q.Register("hardcover.match", Kind{Actions: []string{"link", "noMatch"},
		Resolve: func(ctx context.Context, it dbq.ReviewItem, d Decision) (int64, error) {
			calls = append(calls, call{it, d.Action, d.Choice})
			if failNext {
				return 0, errors.New("Hardcover did not answer")
			}
			return it.BookID, nil
		}})
	it, _ := e.q.Add(ctx, Item{Kind: "hardcover.match", BookID: 2, Reason: "uncertain"})
	orphan, _ := AddTx(ctx, e.st.WQ, Item{Kind: "old.kind", BookID: 3})
	base := len(e.notified())

	if _, err := e.q.Resolve(ctx, 9999, "link", nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown item: %v", err)
	}
	if _, err := e.q.Resolve(ctx, orphan.ID, "link", nil); !errors.Is(err, ErrBadAction) {
		t.Fatalf("unknown kind: %v", err)
	}
	if _, err := e.q.Resolve(ctx, it.ID, "keepOld", nil); !errors.Is(err, ErrBadAction) {
		t.Fatalf("action of another kind: %v", err)
	}
	if _, err := e.q.Resolve(ctx, it.ID, "", nil); !errors.Is(err, ErrBadAction) {
		t.Fatalf("empty action: %v", err)
	}
	failNext = true
	if _, err := e.q.Resolve(ctx, it.ID, "noMatch", nil); err == nil {
		t.Fatal("a failing Resolve reported success")
	}
	failNext = false
	if len(calls) != 1 {
		t.Fatalf("Resolve called %d times for refused requests", len(calls))
	}
	if items := e.items(t); len(items) != 2 {
		t.Fatalf("refused requests removed items: %+v", items)
	}
	if n := e.notified(); len(n) != base {
		t.Fatalf("refused requests published: %+v", n[base:])
	}

	choice := int64(4242)
	kept, err := e.q.Resolve(ctx, it.ID, "link", &choice)
	if err != nil || kept != 2 {
		t.Fatalf("resolve: %d %v", kept, err)
	}
	last := calls[len(calls)-1]
	if last.item.ID != it.ID || last.item.BookID != 2 || last.item.Reason != "uncertain" || last.action != "link" || last.choice == nil || *last.choice != 4242 {
		t.Fatalf("Resolve got %+v", last)
	}
	if _, err := e.st.RQ.GetReviewItem(ctx, it.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("resolved item kept: %v", err)
	}
	n := e.notified()
	if len(n) != base+1 || n[base].action != "resolved" || !slices.Equal(n[base].ids, []int64{it.ID}) {
		t.Fatalf("resolve notifications %+v", n[base:])
	}
	if _, err := e.q.Resolve(ctx, it.ID, "link", &choice); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("resolving twice: %v", err)
	}
}

// A resolver that already removed the item (by deleting its book) still
// resolves cleanly.
func TestResolveWhenItemAlreadyGone(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.q.Register("duplicate", Kind{Actions: []string{"keepOld", "replaceOld", "keepBoth"},
		Resolve: func(ctx context.Context, it dbq.ReviewItem, _ Decision) (int64, error) {
			if _, err := e.st.W.ExecContext(ctx, `DELETE FROM books WHERE id = ?`, it.BookID); err != nil {
				return 0, err
			}
			return it.OtherBookID.Int64, nil
		}})
	it, _ := e.q.Add(ctx, Item{Kind: "duplicate", BookID: 2, OtherBookID: 1, Reason: "sameIsbn"})
	kept, err := e.q.Resolve(ctx, it.ID, "keepOld", nil)
	if err != nil || kept != 1 {
		t.Fatalf("resolve: %d %v", kept, err)
	}
	if items := e.items(t); len(items) != 0 {
		t.Fatalf("left %+v", items)
	}
	if n := e.notified(); n[len(n)-1].action != "resolved" {
		t.Fatalf("notifications %+v", n)
	}
}

// Without a Notify function the queue still works.
func TestNoNotify(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	q := &Queue{Store: e.st}
	q.Register("duplicate", Kind{Actions: []string{"keepBoth"},
		Resolve: func(context.Context, dbq.ReviewItem, Decision) (int64, error) { return 0, nil }})
	it, err := q.Add(ctx, Item{Kind: "duplicate", BookID: 2, OtherBookID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Resolve(ctx, it.ID, "keepBoth", nil); err != nil {
		t.Fatal(err)
	}
	if err := q.Remove(ctx, "duplicate", 2); err != nil {
		t.Fatal(err)
	}
}
