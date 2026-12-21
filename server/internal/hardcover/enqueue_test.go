package hardcover

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"bookserver/internal/events"
	"bookserver/internal/jobs"
	"bookserver/internal/store/storetest"
)

// Pressing Fetch from Hardcover twice must not run two refreshes at once: a
// queued or running refresh that covers the request is returned instead. A
// new token still gets a run of its own after the running one.
func TestEnqueueRefreshOneAtATime(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	jm := jobs.NewManager(st, 1, nil) // not running: jobs stay as they are
	svc := New(st, NewClient("http://127.0.0.1:9"), jm, events.NewBroker())
	svc.Client.SetToken("tok")

	insert := func(full bool, status string) int64 {
		t.Helper()
		params := `{}`
		if full {
			params = `{"full":true}`
		}
		res, err := st.W.ExecContext(ctx, `INSERT INTO jobs (kind, title, status, params, created_at) VALUES (?, 'Hardcover sync', ?, ?, ?)`,
			KindRefresh, status, params, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	count := func() int {
		var n int
		st.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE kind = ? AND status IN ('queued','running')`, KindRefresh).Scan(&n)
		return n
	}

	running := insert(true, "running")
	for i := 0; i < 3; i++ { // the button pressed again and again
		j, err := svc.EnqueueRefresh(ctx, true)
		if err != nil || j.ID != running {
			t.Fatalf("press %d: job %d (%v), want the running %d", i, j.ID, err, running)
		}
	}
	if j, _ := svc.EnqueueRefresh(ctx, false); j.ID != running { // the 30-minute quick one
		t.Fatalf("quick while a full one runs: %d, want %d", j.ID, running)
	}
	if count() != 1 {
		t.Fatalf("%d refreshes active, want 1", count())
	}

	// A new token: checked by a run of its own, queued once.
	j1, err := svc.SetToken(ctx, "new")
	if err != nil || j1.ID == running {
		t.Fatalf("set token: %d %v", j1.ID, err)
	}
	if j2, _ := svc.SetToken(ctx, "newer"); j2.ID != j1.ID {
		t.Fatalf("second token: %d, want the queued %d", j2.ID, j1.ID)
	}
	if count() != 2 {
		t.Fatalf("%d refreshes active, want 2", count())
	}
}

// A running quick refresh does not cover a full one (it skips deletions).
func TestEnqueueRefreshFullAfterQuick(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := New(st, NewClient("http://127.0.0.1:9"), jobs.NewManager(st, 1, nil), events.NewBroker())
	svc.Client.SetToken("tok")
	res, _ := st.W.ExecContext(ctx, `INSERT INTO jobs (kind, title, status, params, created_at) VALUES (?, 'x', 'running', '{}', ?)`, KindRefresh, time.Now())
	quick, _ := res.LastInsertId()
	full, err := svc.EnqueueRefresh(ctx, true)
	if err != nil || full.ID == quick {
		t.Fatalf("full while quick runs: %d %v", full.ID, err)
	}
	if again, _ := svc.EnqueueRefresh(ctx, true); again.ID != full.ID {
		t.Fatalf("second full: %d, want %d", again.ID, full.ID)
	}
}

// Applying details needs hardly any API requests: it does not wait for
// matching to end, while a second match, a sync or a refresh does.
func TestApplyDoesNotWaitForMatching(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	jm := jobs.NewManager(st, 2, nil) // not running
	New(st, NewClient("http://127.0.0.1:9"), jm, events.NewBroker())
	for _, j := range [][2]string{{KindMatch, "running"}, {KindApply, "queued"}, {KindSync, "queued"}} {
		if _, err := st.W.ExecContext(ctx, `INSERT INTO jobs (kind, title, status, params, created_at) VALUES (?, 'x', ?, '{}', ?)`, j[0], j[1], time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	tasks, err := jm.Tasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, tk := range tasks {
		got[tk.Kind] = tk.WaitingFor
	}
	if got[KindApply] != "" || got[KindSync] != "Match books on Hardcover" {
		t.Fatalf("waiting for: apply %q, sync %q", got[KindApply], got[KindSync])
	}
}
