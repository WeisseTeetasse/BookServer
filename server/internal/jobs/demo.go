package jobs

import (
	"context"
	"fmt"
	"time"
)

// Demo counts through a number of steps. It exists to exercise progress
// reporting end to end (server, event stream, UI).
var Demo = Kind{Title: "Demo job", Run: func(ctx context.Context, r *Run) (any, error) {
	p := struct {
		Steps   int `json:"steps"`
		DelayMs int `json:"delayMs"`
		FailAt  int `json:"failAt"`
	}{Steps: 20, DelayMs: 250}
	if err := r.Decode(&p); err != nil {
		return nil, err
	}
	p.Steps = min(max(p.Steps, 1), 10000)
	p.DelayMs = min(max(p.DelayMs, 0), 60000)
	for i := 1; i <= p.Steps; i++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(p.DelayMs) * time.Millisecond):
		}
		if i == p.FailAt {
			return nil, fmt.Errorf("demo failure at step %d", i)
		}
		r.Progress(float64(i)/float64(p.Steps), fmt.Sprintf("Step %d of %d", i, p.Steps))
	}
	return map[string]any{"steps": p.Steps}, nil
}}
