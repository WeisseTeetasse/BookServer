package hardcover

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The refresh schedule, decoding of shelf entries, and the reading journal
// and goals copied on every refresh (docs/hardcover.md "How it works",
// "Reading journal and goals").

// Quick refresh every 30 min, full every 6 h, now when never run or overdue, none without a valid token.
func TestNextRefresh(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	s := f.svc
	within := func(name string, got time.Time, from, to time.Time) {
		t.Helper()
		if got.Before(from) || got.After(to) {
			t.Errorf("%s: %v, want between %v and %v", name, got, from, to)
		}
	}

	before := time.Now()
	next, why := s.nextRefresh(ctx, false)
	within("never refreshed", next, before, time.Now())
	if why != "" {
		t.Errorf("never refreshed: %q", why)
	}

	quick := time.Now().UTC().Add(-10 * time.Minute)
	full := time.Now().UTC().Add(-time.Hour)
	s.updateState(ctx, func(st *syncState) { st.LastRefreshAt, st.LastFullRefreshAt = &quick, &full })
	if next, _ := s.nextRefresh(ctx, false); !next.Equal(quick.Add(30 * time.Minute)) {
		t.Errorf("quick: %v, want %v", next, quick.Add(30*time.Minute))
	}
	if next, _ := s.nextRefresh(ctx, true); !next.Equal(full.Add(6 * time.Hour)) {
		t.Errorf("full: %v, want %v", next, full.Add(6*time.Hour))
	}
	s.RefreshEvery = 15 * time.Minute
	if next, _ := s.nextRefresh(ctx, false); !next.Equal(quick.Add(15 * time.Minute)) {
		t.Errorf("custom interval: %v", next)
	}
	s.RefreshEvery = 0

	overdue := time.Now().UTC().Add(-2 * time.Hour)
	s.updateState(ctx, func(st *syncState) { st.LastRefreshAt = &overdue })
	before = time.Now()
	next, _ = s.nextRefresh(ctx, false)
	within("overdue", next, before, time.Now())

	// After a failure both wait for the next regular refresh.
	failed := time.Now().UTC().Add(-10 * time.Minute)
	s.updateState(ctx, func(st *syncState) { st.RefreshFailedAt, st.LastFullRefreshAt = &failed, nil })
	for _, all := range []bool{false, true} {
		if next, _ := s.nextRefresh(ctx, all); !next.Equal(failed.Add(30 * time.Minute)) {
			t.Errorf("failed, full %v: %v, want %v", all, next, failed.Add(30*time.Minute))
		}
	}

	// Noted while the clock was two days ahead: due now, not in two days.
	ahead := time.Now().UTC().Add(48 * time.Hour)
	s.updateState(ctx, func(st *syncState) {
		st.RefreshFailedAt, st.LastRefreshAt, st.LastFullRefreshAt = &ahead, &ahead, &ahead
	})
	for _, all := range []bool{false, true} {
		before = time.Now()
		next, _ := s.nextRefresh(ctx, all)
		within("clock was ahead", next, before, time.Now())
	}

	s.updateState(ctx, func(st *syncState) { st.TokenRejected = true })
	next, rejected := s.nextRefresh(ctx, true)
	if !next.IsZero() || rejected == "" {
		t.Errorf("rejected token: %v %q", next, rejected)
	}
	s.Client.SetToken("")
	next, noToken := s.nextRefresh(ctx, false)
	if !next.IsZero() || noToken == "" || noToken == rejected {
		t.Errorf("no token: %v %q", next, noToken)
	}
}

// While Hardcover refuses or fails, the regular refresh is tried once per
// interval, not on every look at the clock, and goes on by itself afterwards.
func TestFailedRefreshWaitsForTheNextOne(t *testing.T) {
	f := newSyncFixture(t)
	var down atomic.Bool
	var asked atomic.Int32
	down.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			asked.Add(1)
			http.Error(w, "not now", http.StatusForbidden)
			return
		}
		f.shelf.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	f.svc.Client.Endpoint = srv.URL
	f.svc.RefreshEvery = 1500 * time.Millisecond // looked at every 500 ms
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); f.svc.Jobs.Run(ctx) }()
	go func() { defer wg.Done(); f.svc.Start(ctx) }()
	defer func() { stop(); wg.Wait() }()

	time.Sleep(4 * time.Second)
	// At 0 s, then at most every 1.5 s; retried on every look it would be 8.
	if n := asked.Load(); n < 2 || n > 3 {
		t.Errorf("%d tries in 4 s, want 2 or 3", n)
	}
	down.Store(false)
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if st := f.svc.state(ctx); st.LastRefreshAt != nil {
			if st.RefreshFailedAt != nil || st.LastError != "" || st.TokenRejected {
				t.Errorf("state after a refresh that worked: %+v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no refresh once Hardcover was back")
		}
	}
}

// Refresh jobs are split into the quick and the full task by their params.
func TestRefreshVariant(t *testing.T) {
	for in, want := range map[string]string{`{"full":true}`: "full", `{"full":false}`: "quick", `{}`: "quick", `garbage`: "quick"} {
		if got := refreshVariant(json.RawMessage(in)); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func decodeUB(t *testing.T, raw string) (UserBook, bool) {
	t.Helper()
	var r rawUserBook
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	return r.userBook()
}

// Shelf entries decode with status ids, string numbers, open read first, percent progress and day dates.
func TestUserBookDecoding(t *testing.T) {
	ub, ok := decodeUB(t, `{"id":"5","book_id":42,"status_id":4,"rating":"4.5","updated_at":"2026-12-15T16:32:51.331274+00:00",
		"edition":{"pages":300},
		"user_book_reads":[
			{"id":9,"started_at":"2025-01-01","finished_at":"2025-02-01","progress":100,"progress_pages":300},
			{"id":8,"started_at":"2026-12-01","finished_at":null,"progress":40.5,"progress_pages":"81","edition":{"pages":200}}]}`)
	if !ok || ub.ID != 5 || ub.BookID != 42 || ub.Status != "paused" || ub.Rating == nil || *ub.Rating != 4.5 {
		t.Fatalf("entry: %v %+v", ok, ub)
	}
	if ub.ReadID != 8 || ub.FinishedAt != nil || ub.StartedAt == nil || !ub.StartedAt.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("open read: %+v", ub)
	}
	if ub.Progress == nil || *ub.Progress != 0.405 || ub.ProgressPages == nil || *ub.ProgressPages != 81 || ub.EditionPages == nil || *ub.EditionPages != 200 {
		t.Errorf("progress of the open read: %v %v %v", ub.Progress, ub.ProgressPages, ub.EditionPages)
	}
	if ub.UpdatedAt == nil || ub.UpdatedAt.Format(time.RFC3339) != "2026-12-15T16:32:51Z" {
		t.Errorf("updated at %v", ub.UpdatedAt)
	}

	ub, _ = decodeUB(t, `{"id":6,"book_id":43,"status_id":3,"rating":0,"user_book_reads":[{"id":1,"finished_at":"2026-12-14","progress":100}]}`)
	if ub.Status != "read" || ub.Rating != nil || *ub.Progress != 1 || ub.FinishedAt.Format(time.DateOnly) != "2026-12-14" {
		t.Errorf("read, no rating: %+v", ub)
	}
	// An empty review is no review, and its date and spoiler flag go with it.
	ub, _ = decodeUB(t, `{"id":8,"book_id":45,"status_id":3,"review_raw":"  ","reviewed_at":"2026-12-10T00:00:00","review_has_spoilers":true}`)
	if ub.Review != "" || ub.ReviewedAt != nil || ub.ReviewSpoiler {
		t.Errorf("blank review kept: %+v", ub)
	}
	if _, ok := decodeUB(t, `{"id":7,"book_id":44,"status_id":42}`); ok {
		t.Error("unknown status kept")
	}
}

// user_book_reads.progress is a percentage: 1 means 1 %, 0.5 means 0.5 %.
func TestUserBookProgressIsPercent(t *testing.T) {
	for raw, want := range map[string]float64{"0.5": 0.005, "1": 0.01, "1.5": 0.015, "100": 1} {
		ub, _ := decodeUB(t, `{"id":1,"book_id":2,"status_id":2,"user_book_reads":[{"id":3,"progress":`+raw+`}]}`)
		if ub.Progress == nil {
			t.Errorf("progress %s: none, want %v", raw, want)
		} else if *ub.Progress != want {
			t.Errorf("progress %s: %v, want %v", raw, *ub.Progress, want)
		}
	}
}

func journalAt(t *testing.T, f *syncFixture) string {
	t.Helper()
	v, err := f.svc.setting(context.Background(), keyJournal)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Every event is read though pages are capped; jumps are left out. Journal pages come from page positions, completions count on the finish date; goals replaced; other account dropped.
func TestJournalAndGoals(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	events := []string{
		`{"id":11,"event":"progress_updated","book_id":700,"action_at":"2026-12-10T08:00:00+00:00","journal_date":"2026-12-10T00:00:00","metadata":{"progress_pages":120,"progress_pages_was":100,"pages_delta":40,"user_book_read_id":9}}`,
		`{"id":12,"event":"progress_updated","book_id":700,"action_at":"2026-12-16T19:00:00+00:00","journal_date":"2026-12-16","metadata":{"source":"completion","progress_pages":200,"progress_pages_was":120,"pages_delta":160,"user_book_read_id":9}}`,
		`{"id":13,"event":"user_book_read_finished","book_id":700,"action_at":"2026-12-16T19:00:00+00:00","journal_date":"2026-12-16","metadata":{"user_book_read_id":9,"finished_at":"2026-12-12"}}`,
		`{"id":14,"event":"progress_updated","book_id":701,"journal_date":"2026-12-11","metadata":{"progress_pages":30}}`,
		// No journal date: the local day of the action. 90 -> 100 % is reading.
		`{"id":15,"event":"progress_updated","book_id":702,"action_at":"2026-12-13T12:00:00+00:00","journal_date":null,"metadata":{"progress_pages":300,"progress_pages_was":270,"progress":100,"progress_was":90}}`,
		// A third of a short book in one evening is reading, too.
		`{"id":16,"event":"progress_updated","book_id":703,"journal_date":"2026-12-13","metadata":{"progress_pages":60,"progress_pages_was":20,"progress":50,"progress_was":17}}`,
		// Not a day's reading: marked read from nothing, marked read at 18 %, a catch-up.
		`{"id":17,"event":"progress_updated","book_id":704,"journal_date":"2026-12-14","metadata":{"progress_pages":528,"progress":100,"progress_was":0}}`,
		`{"id":18,"event":"progress_updated","book_id":705,"journal_date":"2026-12-14","metadata":{"progress_pages":117,"progress_pages_was":38,"progress":100,"progress_was":18}}`,
		`{"id":19,"event":"progress_updated","book_id":706,"journal_date":"2026-12-14","metadata":{"progress_pages":585,"progress":63,"progress_was":0}}`,
	}
	var mu sync.Mutex
	var afters []int64
	goal := 50
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		defer mu.Unlock()
		switch req.OperationName {
		case "BookServerGoals":
			fmt.Fprintf(w, `{"data":{"me":[{"goals":[{"id":1,"metric":"book","goal":%d,"progress":12,"start_date":"2026-01-01","end_date":"2026-12-31","state":"active","archived":false,"description":"","completed_at":null}]}]}}`, goal)
		case "BookServerJournal":
			after := int64(req.Variables["after"].(float64))
			afters = append(afters, after)
			var out []string
			for i, e := range events {
				// Hardcover caps a page below the limit asked for.
				if int64(11+i) > after && len(out) < 2 {
					out = append(out, e)
				}
			}
			fmt.Fprintf(w, `{"data":{"reading_journals":[%s]}}`, strings.Join(out, ","))
		default:
			t.Errorf("unexpected operation %q", req.OperationName)
			http.Error(w, "unexpected "+req.OperationName, 400)
		}
	}))
	t.Cleanup(srv.Close)
	f.svc.Client.Endpoint = srv.URL

	logRows := func() string {
		rows, err := f.st.R.Query(`SELECT hc_journal_id, day, hc_book_id, pages FROM reading_log WHERE source = 'hardcover' ORDER BY hc_journal_id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id, book, pages int64
			var day string
			if err := rows.Scan(&id, &day, &book, &pages); err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprintf("%d %s %d %d", id, day, book, pages))
		}
		return strings.Join(out, "; ")
	}
	goals := func() string {
		var n, g int
		_ = f.st.R.QueryRow(`SELECT count(*), coalesce(max(goal), 0) FROM hc_goals`).Scan(&n, &g)
		return fmt.Sprintf("%d goal(s), %d", n, g)
	}

	if err := f.svc.refreshJournalAndGoals(ctx, 42); err != nil {
		t.Fatal(err)
	}
	want := "11 2026-12-10 700 20; 12 2026-12-12 700 80; 14 2026-12-11 701 30; 15 2026-12-13 702 30; 16 2026-12-13 703 40"
	if got := logRows(); got != want {
		t.Errorf("journal:\n got  %s\n want %s", got, want)
	}
	if got := goals(); got != "1 goal(s), 50" {
		t.Errorf("goals: %s", got)
	}

	mu.Lock()
	afters = nil
	goal = 55
	mu.Unlock()
	if err := f.svc.refreshJournalAndGoals(ctx, 42); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(afters) != 1 || afters[0] != 19 { // also past events that were left out
		t.Errorf("asked for events after %v, want [19]", afters)
	}
	mu.Unlock()
	if got := logRows(); got != want {
		t.Errorf("journal after the second refresh: %s", got)
	}
	if got := goals(); got != "1 goal(s), 55" {
		t.Errorf("goals after the second refresh: %s", got)
	}

	// Another Hardcover account: its journal and goals are not ours.
	f.linked(t, 1, 100, 200)
	execSQL(t, f.st, `INSERT INTO reading_log (source, at, book_id, progress_was, progress) VALUES ('library', ?, 1, 0, 0.1)`, t0)
	if err := f.svc.switchUser(ctx, User{ID: 42, Username: "a"}); err != nil {
		t.Fatal(err)
	}
	execSQL(t, f.st, `INSERT INTO annotations (kobo_id, book_id, kind, text, kobo_json, kobo_modified_at, created_at, updated_at, hc_journal_id, hc_hash, hc_choice, hc_sent_at)
		VALUES ('k1', 1, 'highlight', 'Line', '{}', ?1, ?1, ?1, 7001, 'h', 'send', ?1)`, t0)
	// Taken off by hand: stays off on any account (owner's decision, 19 Dec 2026).
	execSQL(t, f.st, `INSERT INTO annotations (kobo_id, book_id, kind, text, kobo_json, kobo_modified_at, created_at, updated_at, hc_choice)
		VALUES ('k2', 1, 'highlight', 'Not this one', '{}', ?1, ?1, ?1, 'skip')`, t0)
	if err := f.svc.switchUser(ctx, User{ID: 43, Username: "b"}); err != nil {
		t.Fatal(err)
	}
	var hc, lib int
	_ = f.st.R.QueryRow(`SELECT (SELECT count(*) FROM reading_log WHERE source = 'hardcover'), (SELECT count(*) FROM reading_log WHERE source = 'library')`).Scan(&hc, &lib)
	if hc != 0 || lib != 1 || goals() != "0 goal(s), 0" || journalAt(t, f) != "" {
		t.Errorf("after switching accounts: %d Hardcover rows, %d library rows, %s", hc, lib, goals())
	}
	var sent int
	_ = f.st.R.QueryRow(`SELECT count(*) FROM annotations WHERE hc_journal_id IS NOT NULL OR hc_choice IS NOT NULL OR hc_sent_at IS NOT NULL`).Scan(&sent)
	if sent != 1 {
		t.Errorf("%d highlights keep a mark of the old account, want only the one skipped by hand", sent)
	}
	var choice sql.NullString
	_ = f.st.R.QueryRow(`SELECT hc_choice FROM annotations WHERE kobo_id = 'k2'`).Scan(&choice)
	if choice.String != "skip" {
		t.Errorf("the highlight taken off by hand lost its mark: %q", choice.String)
	}
}
