package jobs

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

func setup(t *testing.T) (*Manager, *store.Store, func() []dbq.Job, context.CancelFunc) {
	t.Helper()
	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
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

// A demo job runs to done with progress 1 and a result, notifying queued, running and done.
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
}

// A failing job ends failed with its error; a running job can be cancelled; unknown kinds are refused.
func TestFailAndCancel(t *testing.T) {
	m, s, _, _ := setup(t)
	ctx := context.Background()
	f, _ := m.Enqueue(ctx, "demo", "", map[string]int{"steps": 5, "delayMs": 1, "failAt": 2})
	if j := waitStatus(t, s, f.ID, "failed"); !j.Error.Valid {
		t.Fatal("missing error text")
	}
	c, _ := m.Enqueue(ctx, "demo", "", map[string]int{"steps": 1000, "delayMs": 10})
	waitStatus(t, s, c.ID, "running")
	if _, err := m.Cancel(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, s, c.ID, "canceled")

	if _, err := m.Enqueue(ctx, "nope", "", nil); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

// A job running at shutdown stays running and a new manager picks it up again.
func TestShutdownRequeues(t *testing.T) {
	m, s, _, stop := setup(t)
	j, _ := m.Enqueue(context.Background(), "demo", "", map[string]int{"steps": 1000, "delayMs": 10})
	waitStatus(t, s, j.ID, "running")
	stop()
	if got, _ := s.RQ.GetJob(context.Background(), j.ID); got.Status != "running" {
		t.Fatalf("after shutdown: %q", got.Status)
	}
	m2 := NewManager(s, 1, nil)
	m2.Register("demo", Demo)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m2.Run(ctx)
	// Wait until the new manager has claimed it again.
	deadline := time.Now().Add(5 * time.Second)
	for {
		m2.mu.Lock()
		_, ok := m2.running[j.ID]
		m2.mu.Unlock()
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job was not resumed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	m2.Cancel(context.Background(), j.ID)
	waitStatus(t, s, j.ID, "canceled")
}
