package store

import (
	"math"
	"testing"
)

// What a day of looking counts as read, in a book of 300 pages: the distance
// when it can be read in the time (two pages a minute), else what the minutes
// allow (1.2 minutes a page) from where the day began.
func TestLookStep(t *testing.T) {
	for _, c := range []struct {
		name      string
		was, end  float64 // pages
		minutes   int64
		from, to  float64 // pages
		estimated bool
	}{
		{"read on", 30, 36, 6, 30, 36, false},
		{"as fast as it gets", 30, 42, 6, 30, 42, false},
		{"a page too fast", 30, 43, 6, 30, 35, true},
		{"jumped to the end", 30, 299, 12, 30, 40, true},
		{"went back to the start", 200, 6, 6, 0, 6, false},
		{"went back to the middle", 200, 150, 6, 0, 5, true},
		{"did not move", 30, 30, 6, 30, 30, false},
		{"moved without any time", 30, 60, 0, 30, 30, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			from, to, est := lookStep(c.was/300, c.end/300, c.minutes, 300)
			if math.Abs(from*300-c.from) > 1e-6 || math.Abs(to*300-c.to) > 1e-6 || est != c.estimated {
				t.Errorf("pages %.2f to %.2f, estimated %v; want %v to %v, %v", from*300, to*300, est, c.from, c.to, c.estimated)
			}
		})
	}
}
