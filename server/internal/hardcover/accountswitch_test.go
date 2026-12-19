package hardcover

// Pass-3 review, point 1: work on one Hardcover account never crosses into
// another. A quote waits until the new account's shelf is fetched, every
// request of one operation goes out with the token it started with, a late
// answer is not recorded once the token changed, and a token change waits
// only for local writes, never for Hardcover. Only fake servers are used.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// authLog records "operation token" for every request the client makes.
type authLog struct {
	mu   sync.Mutex
	seen []string
}

func (l *authLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.seen...)
}

// recordAuth puts a recorder in front of the fixture's fake Hardcover.
func recordAuth(t *testing.T, f *syncFixture) *authLog {
	t.Helper()
	log := &authLog{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			OperationName string `json:"operationName"`
		}
		_ = json.Unmarshal(body, &req)
		log.mu.Lock()
		log.seen = append(log.seen, req.OperationName+" "+strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		log.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(body))
		f.gate.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	f.svc.Client.Endpoint = srv.URL
	return log
}

func within(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not happen", what)
	}
}

// Quotes are not sent while a new token's account is not fetched in full:
// until then the library still holds the old account's journal ids.
func TestQuotesWaitForTheNewAccount(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	q := Quotes{S: f.svc}
	if _, err := q.Begin(ctx); err != nil {
		t.Fatalf("quotes refused with a fetched account: %v", err)
	}
	if _, err := f.svc.SetToken(ctx, "another"); err != nil {
		t.Fatal(err)
	}
	if !q.Ready() {
		t.Fatal("Ready: a token is set")
	}
	if _, err := q.Begin(ctx); !errors.Is(err, ErrAccountPending) {
		t.Fatalf("quote work began before the new account was fetched: %v", err)
	}
	f.refresh(t)
	if _, err := q.Begin(ctx); err != nil {
		t.Fatalf("quotes still refused after the full fetch: %v", err)
	}
	if err := f.svc.ClearToken(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Begin(ctx); !errors.Is(err, ErrNoToken) {
		t.Fatalf("without a token: %v", err)
	}
}

// Every request of an operation uses the token it began with, and what it
// did is not recorded once the token changed.
func TestLateAnswerIsNotRecordedForTheNewAccount(t *testing.T) {
	f := newSyncFixture(t)
	log := recordAuth(t, f)
	ctx := context.Background()
	q := Quotes{S: f.svc}
	op, err := q.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetToken(ctx, "another"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Client.Me(op); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Client.Me(ctx); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(log.all(), ", "); got != "BookServerMe good, BookServerMe another" {
		t.Errorf("requests went out as %q; the operation must keep its token", got)
	}
	ran := false
	if err := q.Commit(op, func() error { ran = true; return nil }); !errors.Is(err, ErrAccountChanged) || ran {
		t.Errorf("record after the token changed: ran %v, err %v", ran, err)
	}
	// Unpinned work (and anything begun now) is not recorded either until
	// the new account is ready; a fresh operation on it records normally.
	if err := q.Commit(ctx, func() error { ran = true; return nil }); !errors.Is(err, ErrAccountChanged) || ran {
		t.Errorf("record without an operation: ran %v, err %v", ran, err)
	}
	f.refresh(t)
	op2, err := q.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Commit(op2, func() error { ran = true; return nil }); err != nil || !ran {
		t.Errorf("record on the current account: ran %v, err %v", ran, err)
	}
}

// A token change waits for a local record being written (so no record lands
// after it), but never for a request to Hardcover.
func TestTokenChangeWaitsOnlyForLocalRecords(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	q := Quotes{S: f.svc}
	op, err := q.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}

	writing, release := make(chan struct{}), make(chan struct{})
	committed := make(chan error, 1)
	go func() { committed <- q.Commit(op, func() error { close(writing); <-release; return nil }) }()
	within(t, writing, "the record")
	swapped := make(chan struct{})
	go func() {
		_, _ = f.svc.SetToken(ctx, "another")
		close(swapped)
	}()
	select {
	case <-swapped:
		t.Fatal("the token changed while a record of the old account was being written")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	within(t, swapped, "the token change after the record")
	if err := <-committed; err != nil {
		t.Errorf("the record begun before the change: %v", err)
	}

	// A request held by Hardcover does not hold up the next change.
	f.refresh(t)
	op, err = q.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	held, let := f.gate.Hold(t, "BookServerMe")
	answered := make(chan struct{})
	go func() { _, _ = f.svc.Client.Me(op); close(answered) }()
	within(t, held, "the held request")
	cleared := make(chan struct{})
	go func() { _ = f.svc.ClearToken(ctx); close(cleared) }()
	within(t, cleared, "removing the token while a request waits")
	let()
	within(t, answered, "the held answer")
}

// A comparison round stops at the next book once the token changed, and
// what it still sends goes out with the token it began with.
func TestSyncRoundStopsWhenTheTokenChanges(t *testing.T) {
	f := newSyncFixture(t)
	log := recordAuth(t, f)
	f.book(t, 1, 100)
	f.book(t, 2, 200)
	held, let := f.gate.Hold(t, "BookServerInsertUserBook")
	done := make(chan struct{})
	go func() { f.drain(t); close(done) }()
	within(t, held, "the first push")
	f.svc.Client.SetToken("another")
	let()
	within(t, done, "the round")
	if n := f.shelf.calls["BookServerInsertUserBook"]; n != 1 {
		t.Errorf("%d books added after the token changed mid-round, want only the one under way", n)
	}
	for _, s := range log.all() {
		if !strings.HasSuffix(s, " good") {
			t.Errorf("request %q of the round used another token", s)
		}
	}
}

// A round that waited for a comparison lock while the account was reset
// finds no fetched shelf for the new token and compares nothing: an empty
// shelf would otherwise look like every book was removed there.
func TestSyncRoundAfterAResetWaitsForTheShelf(t *testing.T) {
	f := newSyncFixture(t)
	log := recordAuth(t, f)
	f.book(t, 1, 100)
	f.svc.syncMu.Lock()
	done := make(chan struct{})
	go func() { f.drain(t); close(done) }()
	f.svc.Client.SetToken("another") // the reset holds syncMu meanwhile
	f.svc.syncMu.Unlock()
	within(t, done, "the round")
	if got := log.all(); len(got) != 0 {
		t.Errorf("the round talked to Hardcover before the new account was fetched: %v", got)
	}
}

// A new token stops the old account's Hardcover jobs (a running fetch,
// comparisons, duplicate checks) and starts over with one fetch of the new
// account.
// Matching books is not about an account and goes on. What was waiting to
// be sent stays queued, with its retry wait reset, for the new account.
func TestNewTokenStartsTheHardcoverWorkOver(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	if err := f.svc.switchUser(ctx, User{ID: 42, Username: "tester"}); err != nil {
		t.Fatal(err)
	}
	f.book(t, 1, 100)
	execSQL(t, f.st, `UPDATE hc_sync_queue SET attempts = 3, next_at = ?, last_error = 'boom' WHERE book_id = 1`, time.Now().UTC().Add(2*time.Hour))
	enqueue := func(kind string, params any) int64 {
		t.Helper()
		j, err := f.svc.Jobs.Enqueue(ctx, kind, "", params)
		if err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	refresh := enqueue(KindRefresh, RefreshParams{Full: true})
	syncJob := enqueue(KindSync, struct{}{})
	recheck := enqueue(KindRecheck, recheckParams{BookID: 1})
	match := enqueue(KindMatch, MatchParams{All: true})
	status := func(id int64) string {
		t.Helper()
		j, err := f.st.RQ.GetJob(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return j.Status
	}

	// The same token again changes nothing.
	if _, err := f.svc.SetToken(ctx, "good"); err != nil {
		t.Fatal(err)
	}
	if status(syncJob) != "queued" || status(recheck) != "queued" {
		t.Fatal("setting the same token again stopped its jobs")
	}

	job, err := f.svc.SetToken(ctx, "another")
	if err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]int64{"sync": syncJob, "duplicate check": recheck} {
		if s := status(id); s != "canceled" {
			t.Errorf("the old account's %s job is %s, want canceled", name, s)
		}
	}
	if s := status(match); s != "queued" {
		t.Errorf("the match job is %s; matching is not about an account", s)
	}
	// The fetch that had not begun yet takes the new token when it starts,
	// and always runs in full for a token whose shelf was never fetched.
	if job.ID != refresh || status(refresh) != "queued" {
		t.Errorf("the new token is not served by the queued fetch: got job %d (%s), want %d", job.ID, status(job.ID), refresh)
	}
	if n := count(t, f.st, `SELECT count(*) FROM jobs WHERE kind = ? AND status = 'queued'`, KindRefresh); n != 1 {
		t.Errorf("%d fetches queued, want one", n)
	}
	// Once the new account turns out to be another one, what waited is
	// queued again at once, with no retry wait.
	if err := f.svc.switchUser(ctx, User{ID: 7, Username: "other"}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, f.st, `SELECT count(*) FROM hc_sync_queue WHERE book_id = 1 AND attempts = 0 AND last_error IS NULL AND next_at <= ?`, time.Now().UTC()); n != 1 {
		t.Error("the book waiting to be sent is not queued afresh for the new account")
	}

	// Removing the token stops them too.
	syncJob = enqueue(KindSync, struct{}{})
	if err := f.svc.ClearToken(ctx); err != nil {
		t.Fatal(err)
	}
	if s := status(syncJob); s != "canceled" {
		t.Errorf("after removing the token the sync job is %s", s)
	}
}
