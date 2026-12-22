package hardcover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// The Hardcover list widget's sources (docs/widgets.md, hclist) and the
// quotes sent to the Hardcover reading journal (quotes.go, checked live).

// List widget: Want to read plus cached lists, automatic "Up next" choice, list order, limit and total.
func TestHardcoverListWidgetSources(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	execSQL(t, f.st, `INSERT INTO settings (key, value, updated_at) VALUES (?, '{"id":42,"username":"reader"}', ?)`, keyUser, t0)
	now := time.Now().UTC()
	for _, l := range []struct {
		id         int64
		name, slug string
		own, pos   int
	}{{10, "Favourites", "favourites", 1, 0}, {11, "Followed picks", "", 0, 0}, {12, "My Up Next", "my-up-next", 1, 1}} {
		execSQL(t, f.st, `INSERT INTO hc_lists (id, name, slug, books_count, own, position, fetched_at) VALUES (?, ?, ?, 3, ?, ?, ?)`,
			l.id, l.name, l.slug, l.own, l.pos, now)
	}
	for i, b := range []int64{601, 602, 603} {
		execSQL(t, f.st, `INSERT INTO hc_books (id, title, fetched_at) VALUES (?, ?, ?)`, b, fmt.Sprintf("Listed %d", b), now)
		execSQL(t, f.st, `INSERT INTO hc_list_books (list_id, hc_book_id, position) VALUES (12, ?, ?)`, b, 3-i) // reversed
	}
	f.linked(t, 1, 601, 0) // owned
	for _, w := range []struct {
		hc    int64
		added time.Time
	}{{500, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}, {501, time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)}} {
		execSQL(t, f.st, `INSERT INTO hc_books (id, title, fetched_at) VALUES (?, ?, ?)`, w.hc, fmt.Sprintf("Wanted %d", w.hc), now)
		execSQL(t, f.st, `INSERT INTO hc_user_books (hc_book_id, user_book_id, status, date_added, fetched_at) VALUES (?, ?, 'want', ?, ?)`,
			w.hc, w.hc+1000, w.added, now)
	}

	srcs, auto, err := f.svc.ListSources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, s := range srcs {
		keys = append(keys, s.Key)
	}
	if fmt.Sprint(keys) != "[status:want list:10 list:12 list:11]" || auto != "list:12" {
		t.Errorf("sources %v, automatic %s", keys, auto)
	}
	if srcs[0].BooksCount != 2 || srcs[0].URL != "https://hardcover.app/@reader/books/want-to-read" ||
		srcs[2].URL != "https://hardcover.app/@reader/lists/my-up-next" || srcs[3].URL != "" {
		t.Errorf("sources: %+v", srcs)
	}

	src, books, total, owned, err := f.svc.ListSourceBooks(ctx, "", 2)
	if err != nil || src.Key != "list:12" || total != 3 || owned != 1 || len(books) != 2 {
		t.Fatalf("automatic: %v %+v %d %d %d", err, src, total, owned, len(books))
	}
	if books[0].Book.ID != 603 || books[1].Book.ID != 602 || books[0].Position != 1 {
		t.Errorf("list order: %+v", books)
	}
	_, books, _, _, _ = f.svc.ListSourceBooks(ctx, "list:12", 0)
	if len(books) != 3 || books[2].Book.ID != 601 || fmt.Sprint(books[2].Book.LibraryBookIDs) != "[1]" {
		t.Errorf("owned book: %+v", books)
	}
	_, books, total, _, err = f.svc.ListSourceBooks(ctx, SourceWant, 0)
	if err != nil || total != 2 || books[0].Book.ID != 501 || books[1].Book.ID != 500 {
		t.Errorf("want to read: %v %d %+v", err, total, books)
	}
	if _, _, _, _, err := f.svc.ListSourceBooks(ctx, "list:999", 5); !errors.Is(err, ErrUnknownSource) {
		t.Errorf("unknown list: %v", err)
	}
}

// Quotes go to the reading journal as "quote" with page position; edits update, deleted ones are re-added.
func TestQuotesToHardcover(t *testing.T) {
	t.Parallel()
	type call struct {
		op   string
		vars map[string]any
	}
	var mu sync.Mutex
	var calls []call
	updateAnswer := `{"data":{"res":{"id":77,"errors":null}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		calls = append(calls, call{req.OperationName, req.Variables})
		ans := updateAnswer
		mu.Unlock()
		switch req.OperationName {
		case "QuoteExists":
			io.WriteString(w, `{"data":{"reading_journals":[]}}`)
		case "AddQuote":
			if o := req.Variables["o"].(map[string]any); o["entry"] == "bad" {
				io.WriteString(w, `{"data":{"res":{"id":0,"errors":"entry rejected"}}}`)
				return
			}
			io.WriteString(w, `{"data":{"res":{"id":88,"errors":null}}}`)
		case "UpdateQuote":
			io.WriteString(w, ans)
		case "DeleteQuote":
			io.WriteString(w, `{"data":{"res":{"id":77}}}`)
		default:
			t.Errorf("unexpected operation %q", req.OperationName)
			http.Error(w, "unexpected "+req.OperationName, 400)
		}
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL)
	c.Limiter = NewLimiter(1000, time.Second, 100)
	q := Quotes{S: &Service{Client: c}}
	ctx := context.Background()
	if q.Ready() || (Quotes{}).Ready() {
		t.Fatal("ready without a token")
	}
	c.SetToken("x")
	if !q.Ready() {
		t.Fatal("not ready with a token")
	}

	id, err := q.SaveQuote(ctx, 0, 300, "A line worth keeping.", 42, 1)
	if err != nil || id != 88 {
		t.Fatalf("add: %d %v", id, err)
	}
	mu.Lock()
	o, _ := json.Marshal(calls[0].vars["o"])
	mu.Unlock()
	var obj map[string]any
	_ = json.Unmarshal(o, &obj)
	pos, _ := obj["metadata"].(map[string]any)["position"].(map[string]any)
	if calls[0].op != "AddQuote" || obj["event"] != "quote" || obj["entry"] != "A line worth keeping." || obj["book_id"] != 300.0 ||
		obj["privacy_setting_id"] != 1.0 || fmt.Sprint(obj["tags"]) != "[]" || pos["type"] != "pages" || pos["value"] != 42.0 {
		t.Errorf("add request: %s %s", calls[0].op, o)
	}

	if id, err := q.SaveQuote(ctx, 77, 300, "Edited.", 0, 1); err != nil || id != 77 {
		t.Errorf("update: %d %v", id, err)
	}
	mu.Lock()
	last := calls[len(calls)-1]
	updateAnswer = `{"data":{"res":null}}` // deleted on Hardcover
	mu.Unlock()
	if last.op != "UpdateQuote" || last.vars["id"] != 77.0 {
		t.Errorf("update request: %+v", last)
	}
	if id, err := q.SaveQuote(ctx, 77, 300, "Edited.", 0, 1); err != nil || id != 88 {
		t.Errorf("re-add after deletion on Hardcover: %d %v", id, err)
	}
	if _, err := q.SaveQuote(ctx, 0, 300, "bad", 0, 1); err == nil || err.Error() != "entry rejected" {
		t.Errorf("Hardcover's error: %v", err)
	}
	if err := q.DeleteQuote(ctx, 77); err != nil {
		t.Errorf("delete: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if last := calls[len(calls)-1]; last.op != "DeleteQuote" || last.vars["id"] != 77.0 {
		t.Errorf("delete request: %+v", last)
	}
}
