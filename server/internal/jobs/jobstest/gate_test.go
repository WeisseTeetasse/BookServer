package jobstest_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"bookserver/internal/jobs"
	"bookserver/internal/jobs/jobstest"
	"bookserver/internal/store/dbq"
	"bookserver/internal/store/storetest"
)

// A gate holds runs at their start, lets the test pick which one finishes
// first, sees runs that overlap, and keeps a lane's second job from even
// reaching it while the first is held.
func TestGateControlsOrderAndSeesOverlap(t *testing.T) {
	for _, lane := range []string{"", "one"} {
		t.Run("lane="+lane, func(t *testing.T) {
			st, err := storetest.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { st.Close() })
			done := make(chan int64, 4)
			m := jobs.NewManager(st, 2, func(j dbq.Job) {
				if j.Status == "done" {
					done <- j.ID
				}
			})
			g := jobstest.NewGate()
			var mu sync.Mutex
			var order []int64
			m.Register("k", jobs.Kind{Lane: lane, Run: g.Wrap(func(ctx context.Context, r *jobs.Run) (any, error) {
				mu.Lock()
				order = append(order, r.ID())
				mu.Unlock()
				return nil, nil
			})})
			ctx, cancel := context.WithCancel(context.Background())
			stopped := make(chan struct{})
			go func() { m.Run(ctx); close(stopped) }()
			t.Cleanup(func() { cancel(); <-stopped })

			a, _ := m.Enqueue(ctx, "k", "", nil)
			if got := g.WaitStarted(t); got != a.ID {
				t.Fatalf("first held %d, want %d", got, a.ID)
			}
			b, _ := m.Enqueue(ctx, "k", "", nil)
			_, overlapped := g.Started(t, 200*time.Millisecond)
			if overlapped != (lane == "") {
				t.Fatalf("lane %q: second job started while the first was held: %v", lane, overlapped)
			}
			if overlapped { // finish the later job first
				g.Release(b.ID)
				if id := <-done; id != b.ID {
					t.Fatalf("done %d, want %d", id, b.ID)
				}
				g.Release(a.ID)
				<-done
			} else {
				g.Release(a.ID)
				<-done
				if got := g.WaitStarted(t); got != b.ID {
					t.Fatalf("second held %d, want %d", got, b.ID)
				}
				g.Release(b.ID)
				<-done
			}
			want := []int64{a.ID, b.ID}
			wantMax := 1
			if lane == "" {
				want, wantMax = []int64{b.ID, a.ID}, 2
			}
			mu.Lock()
			defer mu.Unlock()
			if len(order) != 2 || order[0] != want[0] || order[1] != want[1] {
				t.Errorf("finish order %v, want %v", order, want)
			}
			if g.MaxRunning() != wantMax {
				t.Errorf("MaxRunning %d, want %d", g.MaxRunning(), wantMax)
			}
		})
	}
}
