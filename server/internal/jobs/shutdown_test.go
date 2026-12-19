package jobs

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
)

// Follow-up 2: a job whose work is finished when the server starts to stop
// is saved as done (not queued again), and its AfterDone clean-up runs only
// after that. A job the stop interrupts stays queued for the next start,
// without its clean-up.
func TestStopAfterFinishedWorkKeepsTheJobDone(t *testing.T) {
	s := openStore(t)
	m := NewManager(s, 1, nil)
	stopping := make(chan struct{})
	var stop func()
	var cleanedWhileQueued, cleaned atomic.Int32
	m.Register("work", Kind{
		Run: func(ctx context.Context, r *Run) (any, error) {
			close(stopping)
			<-ctx.Done() // the server stops while the finished job is being saved
			return map[string]int{"n": 1}, nil
		},
		AfterDone: func(params json.RawMessage) {
			var p struct{ Batch string }
			_ = json.Unmarshal(params, &p)
			j, _ := s.RQ.GetJob(context.Background(), 1)
			if j.Status != "done" {
				cleanedWhileQueued.Add(1)
			}
			if p.Batch == "b1" {
				cleaned.Add(1)
			}
		},
	})
	stop = run(t, m)
	ctx := context.Background()
	j, err := m.Enqueue(ctx, "work", "", map[string]string{"batch": "b1"})
	if err != nil {
		t.Fatal(err)
	}
	<-stopping
	stop()
	got, _ := s.RQ.GetJob(ctx, j.ID)
	if got.Status != "done" || got.Result.String != `{"n":1}` {
		t.Fatalf("job %q (%s), want done with its result", got.Status, got.Result.String)
	}
	if cleaned.Load() != 1 || cleanedWhileQueued.Load() != 0 {
		t.Fatalf("clean-up ran %d times, %d before the job was saved", cleaned.Load(), cleanedWhileQueued.Load())
	}
}

func TestStopInterruptingAJobRequeuesItWithoutCleanUp(t *testing.T) {
	s := openStore(t)
	m := NewManager(s, 1, nil)
	started := make(chan struct{})
	var cleaned atomic.Int32
	m.Register("work", Kind{
		Run: func(ctx context.Context, r *Run) (any, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		},
		AfterDone: func(json.RawMessage) { cleaned.Add(1) },
	})
	stop := run(t, m)
	ctx := context.Background()
	j, err := m.Enqueue(ctx, "work", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	stop()
	got, _ := s.RQ.GetJob(ctx, j.ID)
	if got.Status != "running" || cleaned.Load() != 0 {
		t.Fatalf("job %q, clean-up %d; want it left to be queued again, not cleaned", got.Status, cleaned.Load())
	}
}
