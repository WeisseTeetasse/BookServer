// Package jobstest lets tests take charge of job timing. Many bugs only show
// when two jobs overlap or finish in a certain order; a Gate makes that
// order exact instead of hoping for it.
//
//	g := jobstest.NewGate()
//	k := svc.Kind()
//	k.Run = g.Wrap(k.Run)
//	m.Register(kind, k)
//	...
//	a := g.WaitStarted(t)       // the first run is now held at its start
//	if b, ok := g.Started(t, 200*time.Millisecond); ok { ... } // did a second one start too?
//	g.Release(a)                // let a run go on; pick the order you need
//	if g.MaxRunning() > 1 { t.Error("runs overlapped") }
package jobstest

import (
	"context"
	"sync"
	"testing"
	"time"

	"bookserver/internal/jobs"
)

// Gate holds jobs until the test releases them: every run of a wrapped
// handler at its start, or any job at a point where a hook calls Hold. It
// also counts how many wrapped runs were busy at once.
type Gate struct {
	started chan int64

	mu         sync.Mutex
	release    map[int64]chan struct{}
	running    int
	maxRunning int
}

func NewGate() *Gate {
	return &Gate{started: make(chan int64, 64), release: map[int64]chan struct{}{}}
}

func (g *Gate) slot(id int64) chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	ch, ok := g.release[id]
	if !ok {
		ch = make(chan struct{})
		g.release[id] = ch
	}
	return ch
}

// Wrap returns h held by the gate at its start. A held run that is
// canceled returns ctx.Err() without calling h.
func (g *Gate) Wrap(h jobs.Handler) jobs.Handler {
	return func(ctx context.Context, r *jobs.Run) (any, error) {
		g.mu.Lock()
		g.running++
		g.maxRunning = max(g.maxRunning, g.running)
		g.mu.Unlock()
		defer func() {
			g.mu.Lock()
			g.running--
			g.mu.Unlock()
		}()
		if err := g.Hold(ctx, r.ID()); err != nil {
			return nil, err
		}
		return h(ctx, r)
	}
}

// Hold announces job id at the gate and waits until the test releases it
// or ctx ends. Call it from a test hook to hold a job at any point inside
// its work, e.g. after it loaded a book but before it saves anything.
func (g *Gate) Hold(ctx context.Context, id int64) error {
	ch := g.slot(id)
	g.started <- id
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WaitStarted waits (up to 10 s) for the next run to reach the gate and
// returns its job id.
func (g *Gate) WaitStarted(t testing.TB) int64 {
	t.Helper()
	id, ok := g.Started(t, 10*time.Second)
	if !ok {
		t.Fatal("jobstest: no job started within 10s")
	}
	return id
}

// Started waits up to d for the next run to reach the gate. Use it to check
// that a job does NOT start (ok false) while another one is held.
func (g *Gate) Started(t testing.TB, d time.Duration) (id int64, ok bool) {
	t.Helper()
	select {
	case id := <-g.started:
		return id, true
	case <-time.After(d):
		return 0, false
	}
}

// Release lets job id go on, now or when it arrives. A job is held once:
// after Release, later Holds of the same id pass straight through.
func (g *Gate) Release(id int64) {
	ch := g.slot(id)
	g.mu.Lock()
	defer g.mu.Unlock()
	select {
	case <-ch:
	default:
		close(ch)
	}
}

// MaxRunning is the most wrapped runs that were busy at the same time.
func (g *Gate) MaxRunning() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.maxRunning
}
