package jobs

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// Tasks group runs by kind and variant, recurring ones first, with next run or pause reason.
func TestTasksGroupRuns(t *testing.T) {
	m, s, _, _ := setup(t)
	ctx := context.Background()
	m.Register("tick", Kind{Title: "Tick", Run: Demo.Run, Variant: func(p json.RawMessage) string {
		var v struct{ Full bool }
		if json.Unmarshal(p, &v) == nil && v.Full {
			return "full"
		}
		return "quick"
	}})
	next := time.Now().Add(time.Hour)
	m.DescribeTask("tick", "quick", TaskInfo{Title: "Quick tick", Every: "every hour",
		Next: func(context.Context) (time.Time, string) { return next, "" }})
	m.DescribeTask("tick", "full", TaskInfo{Title: "Full tick", Every: "every day",
		Next: func(context.Context) (time.Time, string) { return time.Time{}, "off" }})

	for i := 0; i < 3; i++ {
		j, _ := m.Enqueue(ctx, "tick", "", map[string]any{"steps": 1, "delayMs": 1})
		waitStatus(t, s, j.ID, "done")
	}
	f, _ := m.Enqueue(ctx, "demo", "", map[string]int{"steps": 3, "delayMs": 1, "failAt": 1})
	waitStatus(t, s, f.ID, "failed")

	tasks, err := m.Tasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 3 {
		t.Fatalf("got %d tasks, want quick, full and demo: %+v", len(tasks), tasks)
	}
	q, full, demo := tasks[0], tasks[1], tasks[2]
	if q.Key != "tick.quick" || q.Runs != 3 || len(q.Recent) != 3 || q.LastRun == nil || q.LastSuccessAt == nil || q.NextRunAt == nil {
		t.Fatalf("quick task: %+v", q)
	}
	if full.Key != "tick.full" || full.Runs != 0 || full.Paused != "off" || full.Kind != "tick" {
		t.Fatalf("full task (never ran, paused): %+v", full)
	}
	if demo.Key != "demo" || demo.Failed != 1 || demo.LastRun == nil || demo.LastRun.Status != "failed" || demo.Every != "" {
		t.Fatalf("demo task: %+v", demo)
	}
}

// Tasks: active jobs show as Active and do not count as runs; Recent holds
// the 12 newest finished runs; LastRun and LastSuccessAt are the newest
// finished and newest successful runs; described titles win, then the
// kind's title, then the kind's name; recurring tasks come first in the
// order they were described, then the other described tasks in that order,
// then the rest by title (never by which ran last); a
// described task that is not recurring shows only once it ran.
func TestTasksDetails(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	m := NewManager(s, 1, nil) // not running: the rows below stay as they are
	noop := func(context.Context, *Run) (any, error) { return nil, nil }
	m.Register("sync", Kind{Title: "Hardcover sync", Run: noop, Variant: func(p json.RawMessage) string {
		var v struct{ Full bool }
		if json.Unmarshal(p, &v) == nil && v.Full {
			return "full"
		}
		return "quick"
	}})
	m.Register("import", Kind{Title: "Import", Run: noop})
	m.Register("thumbs", Kind{Title: "Rebuild thumbnails", Run: noop})
	next := time.Date(2026, 12, 17, 15, 30, 0, 0, time.FixedZone("x", 3600))
	m.DescribeTask("sync", "quick", TaskInfo{Title: "Quick sync", Every: "every 30 minutes",
		Next: func(context.Context) (time.Time, string) { return next, "" }})
	m.DescribeTask("sync", "full", TaskInfo{Title: "Full sync", Every: "every day",
		Next: func(context.Context) (time.Time, string) { return time.Time{}, "No Hardcover token" }})
	m.DescribeTask("import", "", TaskInfo{Title: "Imports", Description: "Books you upload"})
	m.DescribeTask("cleanup", "", TaskInfo{Title: "Cleanup"})

	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	n := 0
	add := func(kind, params, status string) int64 {
		t.Helper()
		n++
		var fin any
		if status != "queued" && status != "running" {
			fin = base.Add(time.Duration(n) * time.Minute)
		}
		res, err := s.W.ExecContext(ctx, `INSERT INTO jobs (kind, title, status, params, created_at, finished_at) VALUES (?, 'x', ?, ?, ?, ?)`,
			kind, status, params, base, fin)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	var quickDone []int64
	for i := 0; i < 14; i++ {
		quickDone = append(quickDone, add("sync", `{}`, "done"))
	}
	lastQuickSuccess := base.Add(time.Duration(n) * time.Minute)
	importDone := add("import", `{"batch":"b"}`, "done")
	quickFailed := add("sync", `{"full":false}`, "failed")
	importQueued := add("import", `{"batch":"c"}`, "queued")
	legacy := add("legacy", `{}`, "failed")
	thumbs := add("thumbs", `{}`, "canceled")
	quickRunning := add("sync", `{}`, "running")

	tasks, err := m.Tasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	byKey := map[string]Task{}
	for _, tk := range tasks {
		keys = append(keys, tk.Key)
		byKey[tk.Key] = tk
	}
	if want := []string{"sync.quick", "sync.full", "import", "legacy", "thumbs"}; !slices.Equal(keys, want) {
		t.Fatalf("tasks %v, want %v", keys, want)
	}
	// A new run does not move a row.
	add("legacy", `{}`, "running")
	add("import", `{"batch":"d"}`, "done")
	again, err := m.Tasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var keys2 []string
	for _, tk := range again {
		keys2 = append(keys2, tk.Key)
	}
	if !slices.Equal(keys2, keys) {
		t.Fatalf("after new runs: %v, want unchanged %v", keys2, keys)
	}
	q := byKey["sync.quick"]
	if q.Title != "Quick sync" || q.Kind != "sync" || q.Runs != 15 || q.Failed != 1 || q.Active == nil || q.Active.ID != quickRunning {
		t.Fatalf("quick: %+v", q)
	}
	if q.LastRun == nil || q.LastRun.ID != quickFailed || q.LastSuccessAt == nil || !q.LastSuccessAt.Equal(lastQuickSuccess) {
		t.Fatalf("quick last run %+v, last success %v (want %v)", q.LastRun, q.LastSuccessAt, lastQuickSuccess)
	}
	if len(q.Recent) != 12 || q.Recent[0].ID != quickFailed || q.Recent[0].Status != "failed" ||
		q.Recent[1].ID != quickDone[13] || q.Recent[11].ID != quickDone[3] || q.Recent[0].FinishedAt == nil {
		t.Fatalf("quick recent: %+v", q.Recent)
	}
	if q.NextRunAt == nil || !q.NextRunAt.Equal(next) || q.NextRunAt.Location() != time.UTC || q.Paused != "" {
		t.Fatalf("quick next: %v %q", q.NextRunAt, q.Paused)
	}
	f := byKey["sync.full"]
	if f.Runs != 0 || f.LastRun != nil || f.Active != nil || f.Paused != "No Hardcover token" || f.NextRunAt != nil || len(f.Recent) != 0 {
		t.Fatalf("full: %+v", f)
	}
	im := byKey["import"]
	if im.Title != "Imports" || im.Description != "Books you upload" || im.Runs != 1 || im.LastRun == nil || im.LastRun.ID != importDone ||
		im.Active == nil || im.Active.ID != importQueued || im.Every != "" {
		t.Fatalf("import: %+v", im)
	}
	if lg := byKey["legacy"]; lg.Title != "legacy" || lg.Failed != 1 || lg.LastRun == nil || lg.LastRun.ID != legacy || lg.LastSuccessAt != nil {
		t.Fatalf("legacy (kind no longer registered): %+v", lg)
	}
	if th := byKey["thumbs"]; th.Title != "Rebuild thumbnails" || th.Runs != 1 || th.Failed != 0 || th.LastRun.ID != thumbs || th.LastSuccessAt != nil {
		t.Fatalf("thumbs (kind title, canceled run): %+v", th)
	}
}

// A task whose newest runs are waiting still shows the run that is going
// (the case behind "every row says Waiting for a free worker"), and counts
// running and waiting runs. Without a running one, Active is the waiting run
// that starts next (the oldest).
func TestTasksActivePrefersRunning(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	m := NewManager(s, 1, nil)
	noop := func(context.Context, *Run) (any, error) { return nil, nil }
	m.Register("match", Kind{Title: "Match", Run: noop})
	m.Register("kepub", Kind{Title: "KEPUB", Run: noop})
	add := func(kind, status string) int64 {
		t.Helper()
		res, err := s.W.ExecContext(ctx, `INSERT INTO jobs (kind, title, status, params, created_at) VALUES (?, 'x', ?, '{}', ?)`, kind, status, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	run1 := add("match", "running")
	add("match", "running")
	add("match", "queued")
	add("match", "queued")
	add("match", "queued")
	nextKepub := add("kepub", "queued")
	add("kepub", "queued")

	tasks, err := m.Tasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Task{}
	for _, tk := range tasks {
		by[tk.Key] = tk
	}
	mt := by["match"]
	if mt.Running != 2 || mt.Waiting != 3 || mt.Active == nil || mt.Active.Status != "running" || mt.Runs != 0 {
		t.Fatalf("match: running %d waiting %d active %+v", mt.Running, mt.Waiting, mt.Active)
	}
	if mt.Active.ID < run1 {
		t.Fatalf("active %d is not one of the running runs", mt.Active.ID)
	}
	kp := by["kepub"]
	if kp.Running != 0 || kp.Waiting != 2 || kp.Active == nil || kp.Active.ID != nextKepub {
		t.Fatalf("kepub: running %d waiting %d active %+v (want next %d)", kp.Running, kp.Waiting, kp.Active, nextKepub)
	}
}

// A waiting task says which running task it waits for when they share a lane;
// a task outside the lane waits for a free worker.
func TestTasksWaitingFor(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	m := NewManager(s, 1, nil)
	noop := func(context.Context, *Run) (any, error) { return nil, nil }
	m.Register("match", Kind{Title: "Match books", Run: noop, Lane: "hc"})
	m.Register("apply", Kind{Title: "Apply details", Run: noop, Lane: "hc"})
	m.Register("kepub", Kind{Title: "KEPUB", Run: noop})
	for _, j := range [][2]string{{"match", "running"}, {"match", "queued"}, {"apply", "queued"}, {"kepub", "queued"}} {
		if _, err := s.W.ExecContext(ctx, `INSERT INTO jobs (kind, title, status, params, created_at) VALUES (?, 'x', ?, '{}', ?)`, j[0], j[1], time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	waits := func() map[string]string {
		tasks, err := m.Tasks(ctx)
		if err != nil {
			t.Fatal(err)
		}
		by := map[string]string{}
		for _, tk := range tasks {
			by[tk.Key] = tk.WaitingFor
		}
		return by
	}
	if w := waits(); w["apply"] != "Match books" || w["match"] != "" || w["kepub"] != "" {
		t.Fatalf("waiting for: %v", w)
	}
	// Nothing runs in the lane any more: only a worker is missing.
	if _, err := s.W.ExecContext(ctx, `UPDATE jobs SET status = 'done' WHERE status = 'running'`); err != nil {
		t.Fatal(err)
	}
	if w := waits(); w["apply"] != "" {
		t.Fatalf("free lane, waiting for: %v", w)
	}
}
