package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
	"bookserver/internal/store/storetest"
)

// recorder collects the jobs passed to the Notifier.
type recorder struct {
	mu   sync.Mutex
	jobs []dbq.Job
}

func (r *recorder) notify(j dbq.Job) { r.mu.Lock(); r.jobs = append(r.jobs, j); r.mu.Unlock() }

func (r *recorder) all() []dbq.Job {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]dbq.Job(nil), r.jobs...)
}

func (r *recorder) statuses(id int64) []string {
	var out []string
	for _, j := range r.all() {
		if j.ID == id {
			out = append(out, j.Status)
		}
	}
	return out
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := storetest.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// run starts m and returns a stop function that waits until Run returned.
func run(t *testing.T, m *Manager) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	var once sync.Once
	stop = func() { once.Do(func() { cancel(); <-done }) }
	t.Cleanup(stop)
	return stop
}

// waitFor polls until cond holds or the deadline passes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Enqueue stores a queued job with the kind's title (unless one is given)
// and the params as JSON, and tells the notifier; unknown kinds are refused.
func TestEnqueuePersistsQueued(t *testing.T) {
	s := openStore(t)
	rec := &recorder{}
	m := NewManager(s, 1, rec.notify)
	m.Register("work", Kind{Title: "Some work", Run: func(context.Context, *Run) (any, error) { return nil, nil }})
	ctx := context.Background()

	j, err := m.Enqueue(ctx, "work", "", map[string]int{"n": 3})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.RQ.GetJob(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "queued" || got.Kind != "work" || got.Title != "Some work" || got.Params != `{"n":3}` ||
		got.StartedAt.Valid || got.FinishedAt.Valid || got.CreatedAt.IsZero() {
		t.Fatalf("stored job: %+v", got)
	}
	if st := rec.statuses(j.ID); len(st) != 1 || st[0] != "queued" {
		t.Fatalf("notified %v, want [queued]", st)
	}
	j2, _ := m.Enqueue(ctx, "work", "Named", nil)
	if j2.Title != "Named" || j2.Params != "{}" || j2.ID <= j.ID {
		t.Fatalf("own title, no params: %+v", j2)
	}
	if _, err := m.Enqueue(ctx, "nope", "", nil); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("unknown kind: %v", err)
	}
	if _, err := m.Enqueue(ctx, "work", "", map[string]any{"bad": func() {}}); err == nil {
		t.Fatal("params that are not JSON were accepted")
	}
	if n, _ := s.RQ.ListJobs(ctx, 10); len(n) != 2 {
		t.Fatalf("%d jobs stored, want 2", len(n))
	}
}

// A registered kind runs to done with its result; an error ends as failed
// with the error text; a panic is caught and ends as failed too; a failed
// job keeps its last progress and message; a done one ends at progress 1.
func TestOutcomes(t *testing.T) {
	s := openStore(t)
	rec := &recorder{}
	m := NewManager(s, 2, rec.notify)
	var gotParams sync.Map
	m.Register("ok", Kind{Title: "OK", Run: func(ctx context.Context, r *Run) (any, error) {
		var p struct{ Name string }
		if err := r.Decode(&p); err != nil {
			return nil, err
		}
		gotParams.Store(r.ID(), p.Name)
		r.Progress(0.5, "halfway")
		return map[string]string{"hello": p.Name}, nil
	}})
	m.Register("fail", Kind{Title: "Fail", Run: func(ctx context.Context, r *Run) (any, error) {
		r.Progress(0.42, "stuck at the answer")
		return nil, errors.New("disk on fire")
	}})
	m.Register("panic", Kind{Title: "Panic", Run: func(ctx context.Context, r *Run) (any, error) {
		var counts map[string]int
		counts["x"] = 1 // writing to a nil map panics
		return nil, nil
	}})
	run(t, m)
	ctx := context.Background()
	ok, _ := m.Enqueue(ctx, "ok", "", map[string]string{"name": "world"})
	fail, _ := m.Enqueue(ctx, "fail", "", nil)
	pan, _ := m.Enqueue(ctx, "panic", "", nil)

	done := waitStatus(t, s, ok.ID, "done")
	if done.Result.String != `{"hello":"world"}` || done.Progress != 1 || done.Message != "halfway" || done.Error.Valid ||
		!done.StartedAt.Valid || !done.FinishedAt.Valid {
		t.Fatalf("done: %+v", done)
	}
	if v, _ := gotParams.Load(ok.ID); v != "world" {
		t.Fatalf("handler saw params %v", v)
	}
	f := waitStatus(t, s, fail.ID, "failed")
	if f.Error.String != "disk on fire" || f.Progress != 0.42 || f.Message != "stuck at the answer" || f.Result.Valid {
		t.Fatalf("failed: %+v", f)
	}
	p := waitStatus(t, s, pan.ID, "failed")
	if !strings.Contains(p.Error.String, "internal error") {
		t.Fatalf("panic: %+v", p)
	}
	for id, outcome := range map[int64]string{ok.ID: "done", fail.ID: "failed", pan.ID: "failed"} {
		waitFor(t, "the final notification", func() bool {
			st := rec.statuses(id)
			return len(st) > 0 && st[len(st)-1] == outcome
		})
		if st := rec.statuses(id); len(st) < 3 || st[0] != "queued" || st[1] != "running" {
			t.Errorf("job %d notifications %v: want queued, running ..., %s", id, st, outcome)
		}
	}
}

// A job of a kind that is not registered (any more) fails instead of
// blocking the queue.
func TestUnregisteredKindFails(t *testing.T) {
	s := openStore(t)
	m := NewManager(s, 1, nil)
	j, err := s.WQ.CreateJob(context.Background(), dbq.CreateJobParams{Kind: "gone", Params: "{}", CreatedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	run(t, m)
	if got := waitStatus(t, s, j.ID, "failed"); !strings.Contains(got.Error.String, ErrUnknownKind.Error()) {
		t.Fatalf("error %q", got.Error.String)
	}
}

// Cancel drops a queued job at once; cancelling it again or cancelling a
// finished job changes nothing; an unknown id is an error.
func TestCancelQueued(t *testing.T) {
	s := openStore(t)
	rec := &recorder{}
	m := NewManager(s, 1, rec.notify) // not running: jobs stay queued
	m.Register("work", Kind{Run: func(context.Context, *Run) (any, error) { return nil, nil }})
	ctx := context.Background()
	j, _ := m.Enqueue(ctx, "work", "", nil)
	c, err := m.Cancel(ctx, j.ID)
	if err != nil || c.Status != "canceled" || !c.FinishedAt.Valid {
		t.Fatalf("cancel queued: %+v %v", c, err)
	}
	if st := rec.statuses(j.ID); len(st) != 2 || st[1] != "canceled" {
		t.Fatalf("notifications %v", st)
	}
	again, err := m.Cancel(ctx, j.ID)
	if err != nil || again.Status != "canceled" || !again.FinishedAt.Time.Equal(c.FinishedAt.Time) {
		t.Fatalf("cancel twice: %+v %v", again, err)
	}
	if st := rec.statuses(j.ID); len(st) != 2 {
		t.Fatalf("a second cancel notified again: %v", st)
	}
	if _, err := m.Cancel(ctx, 9999); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unknown id: %v", err)
	}
	// A cancelled job is never run.
	ran := make(chan int64, 1)
	m.Register("work", Kind{Run: func(_ context.Context, r *Run) (any, error) { ran <- r.ID(); return nil, nil }})
	run(t, m)
	j2, _ := m.Enqueue(ctx, "work", "", nil)
	waitStatus(t, s, j2.ID, "done")
	if id := <-ran; id != j2.ID {
		t.Fatalf("ran job %d, want only %d", id, j2.ID)
	}
}

// Cancel stops a running job: its context ends and it turns canceled, also
// when the handler wraps ctx.Err() in its own error.
func TestCancelRunning(t *testing.T) {
	s := openStore(t)
	m := NewManager(s, 1, nil)
	started := make(chan int64, 2)
	m.Register("wait", Kind{Run: func(ctx context.Context, r *Run) (any, error) {
		started <- r.ID()
		<-ctx.Done()
		return nil, fmt.Errorf("stopped while waiting: %w", ctx.Err())
	}})
	run(t, m)
	ctx := context.Background()
	j, _ := m.Enqueue(ctx, "wait", "", nil)
	if id := <-started; id != j.ID {
		t.Fatalf("started %d", id)
	}
	got, err := m.Cancel(ctx, j.ID)
	if err != nil || got.ID != j.ID {
		t.Fatalf("cancel running: %+v %v", got, err)
	}
	c := waitStatus(t, s, j.ID, "canceled")
	if c.Error.Valid || !c.FinishedAt.Valid {
		t.Fatalf("canceled job: %+v", c)
	}
}

// Jobs persist and resume: a job running when the manager stops stays
// "running" in the database, a queued one stays queued, and the next
// Manager.Run runs both again from the start with their params.
func TestRestartResumesJobs(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()

	first := NewManager(s, 1, nil)
	started := make(chan int64, 1)
	first.Register("step", Kind{Run: func(ctx context.Context, r *Run) (any, error) {
		r.Progress(0.5, "half")
		started <- r.ID()
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	stop := run(t, first)
	a, _ := first.Enqueue(ctx, "step", "", map[string]string{"name": "a"})
	if id := <-started; id != a.ID {
		t.Fatalf("started %d", id)
	}
	b, _ := first.Enqueue(ctx, "step", "", map[string]string{"name": "b"})
	stop()
	if j, _ := s.RQ.GetJob(ctx, a.ID); j.Status != "running" {
		t.Fatalf("interrupted job: %q, want running", j.Status)
	}
	if j, _ := s.RQ.GetJob(ctx, b.ID); j.Status != "queued" {
		t.Fatalf("waiting job: %q, want queued", j.Status)
	}

	second := NewManager(s, 1, nil)
	var mu sync.Mutex
	var order []string
	second.Register("step", Kind{Run: func(ctx context.Context, r *Run) (any, error) {
		var p struct{ Name string }
		r.Decode(&p)
		mu.Lock()
		order = append(order, p.Name)
		mu.Unlock()
		return p.Name, nil
	}})
	run(t, second)
	ja := waitStatus(t, s, a.ID, "done")
	jb := waitStatus(t, s, b.ID, "done")
	if ja.Result.String != `"a"` || jb.Result.String != `"b"` {
		t.Fatalf("results %q %q", ja.Result.String, jb.Result.String)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 || order[0] != "a" || order[1] != "b" {
		t.Fatalf("handler runs %v, want [a b] (each once, oldest first)", order)
	}
}

// Progress is throttled per job: at most one event per 100 ms (10/s) and
// one database write per second, however often it is called; the first
// call always goes out.
func TestProgressThrottled(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	if _, err := s.W.ExecContext(ctx, `CREATE TABLE progress_writes (n INTEGER);
		CREATE TRIGGER count_progress_writes AFTER UPDATE OF progress, message ON jobs
		BEGIN INSERT INTO progress_writes VALUES (1); END;`); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var events []dbq.Job
	m := NewManager(s, 1, func(j dbq.Job) { mu.Lock(); events = append(events, j); mu.Unlock() })
	if _, err := s.WQ.CreateJob(ctx, dbq.CreateJobParams{Kind: "burst", Params: "{}", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	j, err := s.WQ.ClaimNextJob(ctx, sql.NullTime{Time: time.Now().UTC(), Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	r := &Run{m: m, job: j, Params: json.RawMessage(j.Params)}

	start := time.Now()
	calls := 0
	for time.Since(start) < 350*time.Millisecond {
		calls++
		r.Progress(float64(calls%1000)/1000, fmt.Sprintf("item %d", calls))
	}
	elapsed := time.Since(start)

	mu.Lock()
	nEvents := len(events)
	mu.Unlock()
	var nWrites int
	if err := s.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM progress_writes`).Scan(&nWrites); err != nil {
		t.Fatal(err)
	}
	maxEvents := 1 + int(elapsed/eventEvery)
	maxWrites := 1 + int(elapsed/dbEvery)
	if nEvents < 2 || nEvents > maxEvents {
		t.Fatalf("%d calls in %v gave %d events, want 2..%d", calls, elapsed, nEvents, maxEvents)
	}
	if nWrites < 1 || nWrites > maxWrites {
		t.Fatalf("%d calls in %v gave %d database writes, want 1..%d", calls, elapsed, nWrites, maxWrites)
	}
	// Values are clamped to 0..1.
	r.lastEvent = time.Time{}
	r.Progress(7, "over")
	mu.Lock()
	last := events[len(events)-1]
	mu.Unlock()
	if last.Progress != 1 || last.Message != "over" {
		t.Fatalf("clamped event: %+v", last)
	}
}

// Finished runs are pruned after seven days; newer runs and unfinished
// jobs stay.
func TestPruneOldRuns(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	add := func(status string, finished time.Time) int64 {
		t.Helper()
		var fin any
		if !finished.IsZero() {
			fin = finished
		}
		res, err := s.W.ExecContext(ctx, `INSERT INTO jobs (kind, title, status, created_at, finished_at) VALUES ('old', 'x', ?, ?, ?)`,
			status, now.AddDate(0, 0, -30), fin)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	oldDone := add("done", now.AddDate(0, 0, -8))
	oldFailed := add("failed", now.AddDate(0, 0, -7).Add(-time.Hour))
	oldCanceled := add("canceled", now.AddDate(0, 0, -9))
	recent := add("failed", now.AddDate(0, 0, -6))
	fresh := add("done", now.Add(-time.Hour))

	m := NewManager(s, 1, nil)
	run(t, m)
	waitFor(t, "old runs pruned", func() bool {
		for _, id := range []int64{oldDone, oldFailed, oldCanceled} {
			if _, err := s.RQ.GetJob(ctx, id); !errors.Is(err, sql.ErrNoRows) {
				return false
			}
		}
		return true
	})
	for _, id := range []int64{recent, fresh} {
		if _, err := s.RQ.GetJob(ctx, id); err != nil {
			t.Errorf("job %d pruned too early: %v", id, err)
		}
	}
}

// PERF-04: progress events leave the params out, so their size does not
// grow with the job's input (an index job lists every book id); the job's
// own params stay untouched for the handler and in the database.
func TestProgressEventsLeaveParamsOut(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	rec := &recorder{}
	m := NewManager(s, 1, rec.notify)
	big := `{"ids":[` + strings.Repeat("1234,", 2000) + `1]}`
	if _, err := s.WQ.CreateJob(ctx, dbq.CreateJobParams{Kind: "index", Params: big, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	j, err := s.WQ.ClaimNextJob(ctx, sql.NullTime{Time: time.Now().UTC(), Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	r := &Run{m: m, job: j, Params: json.RawMessage(j.Params)}
	r.Progress(0.5, "half way")

	evs := rec.all()
	if len(evs) != 1 {
		t.Fatalf("got %d events, want 1", len(evs))
	}
	if evs[0].Params != "" || evs[0].Progress != 0.5 || evs[0].Message != "half way" || evs[0].Status != "running" {
		t.Fatalf("progress event = %+v, want progress and message without params", evs[0])
	}
	if string(r.Params) != big || r.job.Params != big {
		t.Fatal("the run lost its own params")
	}
	stored, err := s.RQ.GetJob(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Params != big {
		t.Fatal("the stored job lost its params")
	}
}

// "queued" is told before any worker may take the job, so nobody hears
// "running" first. The worker here is awake and looking while it is told.
func TestQueuedIsToldBeforeTheJobStarts(t *testing.T) {
	s := openStore(t)
	rec := &recorder{}
	var m *Manager
	early := make(chan string, 1)
	m = NewManager(s, 2, func(j dbq.Job) {
		if j.Status == "queued" {
			m.poke()
			for end := time.Now().Add(200 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
				if got, err := s.RQ.GetJob(context.Background(), j.ID); err != nil || got.Status != "queued" {
					early <- got.Status
					break
				}
			}
		}
		rec.notify(j)
	})
	m.Register("work", Kind{Run: func(context.Context, *Run) (any, error) { return nil, nil }})
	run(t, m)
	j, err := m.Enqueue(context.Background(), "work", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the final notification", func() bool {
		st := rec.statuses(j.ID)
		return len(st) > 0 && st[len(st)-1] == "done"
	})
	select {
	case st := <-early:
		t.Errorf("the job was %q while it was being told as queued", st)
	default:
	}
	if st := rec.statuses(j.ID); !slices.Equal(st, []string{"queued", "running", "done"}) {
		t.Errorf("notifications %v, want queued, running, done", st)
	}
}
