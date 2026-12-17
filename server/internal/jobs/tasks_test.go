package jobs

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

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
