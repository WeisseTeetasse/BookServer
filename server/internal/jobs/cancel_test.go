package jobs

import (
	"context"
	"testing"
	"time"

	"bookserver/internal/store/dbq"
)

// BS-14: a cancel that lands after a worker claimed a job but before the job
// began is kept: the job never starts its work and ends "canceled", and the
// cancel answers "canceled" rather than "running".
func TestCancelBetweenClaimAndStartIsKept(t *testing.T) {
	s := openStore(t)
	rec := &recorder{}
	m := NewManager(s, 1, rec.notify)
	ran := false
	m.Register("quick", Kind{Run: func(ctx context.Context, r *Run) (any, error) {
		ran = true // ignores ctx on purpose: it must not be called at all
		return nil, nil
	}})
	claimed := make(chan struct{})
	m.afterClaim = func(ctx context.Context, j dbq.Job) {
		close(claimed)
		select { // hold the worker here until the cancel has landed
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
			t.Error("the cancel never reached the claimed job")
		}
	}
	run(t, m)
	ctx := context.Background()
	j, err := m.Enqueue(ctx, "quick", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-claimed
	got, err := m.Cancel(ctx, j.ID)
	if err != nil || got.Status != "canceled" {
		t.Fatalf("cancel answered %q, %v; want canceled", got.Status, err)
	}
	if ran {
		t.Error("the job's work ran after it was canceled")
	}
	fin, _ := s.RQ.GetJob(ctx, j.ID)
	if fin.Status != "canceled" {
		t.Errorf("job ended %q, want canceled", fin.Status)
	}
}
