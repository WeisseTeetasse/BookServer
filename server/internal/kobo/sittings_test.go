package kobo

import (
	"context"
	"testing"
	"time"

	"bookserver/internal/home"
)

// The web reader reports every few pages. That is one sitting, not one per
// report.
func TestWebReaderIsOneSitting(t *testing.T) {
	r := newSharer(t).reading()
	begin := lookDay(4, 10, 0)
	for i := 1; i <= 10; i++ {
		r.web("w1", begin.Add(time.Duration(i)*time.Minute), "a2", i*60)
	}
	// Slower pages, so some reports bring no whole minute.
	begin = lookDay(4, 20, 0)
	for i := 1; i <= 6; i++ {
		r.web("w2", begin.Add(time.Duration(i)*50*time.Second), "a3", i*50)
	}
	year := 0
	h, err := (&home.Service{Store: r.st}).StatsHabits(context.Background(), &year)
	if err != nil {
		t.Fatal(err)
	}
	if h.Sittings == nil || h.Sittings.Count != 2 || h.Sittings.LongestMinutes != 10 {
		t.Errorf("sittings = %+v, want 2, the longest 10 minutes", h.Sittings)
	}
}
