package jobs

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
	"bookserver/internal/store/storetest"
)

func setup(t *testing.T) (*Manager, *store.Store, func() []dbq.Job, context.CancelFunc) {
	t.Helper()
	s, err := storetest.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	var mu sync.Mutex
	var seen []dbq.Job
	m := NewManager(s, 2, func(j dbq.Job) { mu.Lock(); seen = append(seen, j); mu.Unlock() })
	m.Register("demo", Demo)
	// stop cancels Run and waits until it has returned (workers stopped).
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	var once sync.Once
	stop := func() { once.Do(func() { cancel(); <-done }) }
	t.Cleanup(stop)
	return m, s, func() []dbq.Job { mu.Lock(); defer mu.Unlock(); return append([]dbq.Job(nil), seen...) }, stop
}

func waitStatus(t *testing.T, s *store.Store, id int64, want string) dbq.Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, err := s.RQ.GetJob(context.Background(), id)
		if err == nil && j.Status == want {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	j, _ := s.RQ.GetJob(context.Background(), id)
	t.Fatalf("job %d: status %q, want %q", id, j.Status, want)
	return j
}

// The demo kind runs to done with progress 1 and a result, notifying
// queued, running and done; with failAt it ends failed with its error; it
// stops when cancelled.
// (Outcomes, cancelling and resuming in general: manager_test.go.)
func TestRunToDone(t *testing.T) {
	m, s, seen, _ := setup(t)
	j, err := m.Enqueue(context.Background(), "demo", "", map[string]int{"steps": 5, "delayMs": 5})
	if err != nil {
		t.Fatal(err)
	}
	done := waitStatus(t, s, j.ID, "done")
	if done.Progress != 1 || !done.Result.Valid {
		t.Fatalf("finished job: %+v", done)
	}
	if n := len(seen()); n < 3 {
		t.Fatalf("expected queued, running and done notifications, got %d", n)
	}
	f, _ := m.Enqueue(context.Background(), "demo", "", map[string]int{"steps": 5, "delayMs": 1, "failAt": 2})
	if j := waitStatus(t, s, f.ID, "failed"); !j.Error.Valid {
		t.Fatal("failAt: missing error text")
	}
	c, _ := m.Enqueue(context.Background(), "demo", "", map[string]int{"steps": 1000, "delayMs": 10})
	waitStatus(t, s, c.ID, "running")
	// The answer already says "canceled": the run stops within a step, and
	// Cancel waits for that rather than answering "running".
	if got, err := m.Cancel(context.Background(), c.ID); err != nil || got.Status != "canceled" {
		t.Fatalf("cancel answered %q, %v", got.Status, err)
	}
}

// Jobs in one lane (all Hardcover work) run one at a time even with free
// workers; a job outside the lane takes the other worker meanwhile.
func TestLaneRunsOneAtATime(t *testing.T) {
	m, s, _, _ := setup(t)
	var mu sync.Mutex
	inLane, most := 0, 0
	laneJob := Kind{Lane: "hc", Run: func(ctx context.Context, r *Run) (any, error) {
		mu.Lock()
		inLane++
		most = max(most, inLane)
		mu.Unlock()
		time.Sleep(80 * time.Millisecond)
		mu.Lock()
		inLane--
		mu.Unlock()
		return nil, nil
	}}
	m.Register("match", laneJob)
	m.Register("fetch", laneJob)
	ctx := context.Background()
	a, _ := m.Enqueue(ctx, "match", "", nil)
	b, _ := m.Enqueue(ctx, "match", "", nil)
	c, _ := m.Enqueue(ctx, "fetch", "", nil)
	other, _ := m.Enqueue(ctx, "demo", "", map[string]int{"steps": 2, "delayMs": 10})
	// The demo job does not wait for the lane: it finishes while the lane is
	// still on its first or second job.
	waitStatus(t, s, other.ID, "done")
	if j, _ := s.RQ.GetJob(ctx, c.ID); j.Status == "done" {
		t.Errorf("the job outside the lane waited for the lane")
	}
	for _, id := range []int64{a.ID, b.ID, c.ID} {
		waitStatus(t, s, id, "done")
	}
	if most != 1 {
		t.Fatalf("%d lane jobs ran at once, want 1", most)
	}
}
