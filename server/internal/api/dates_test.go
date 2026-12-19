package api

import (
	"encoding/json"
	"testing"
	"time"
	_ "time/tzdata" // Europe/Vienna on any machine
)

// Days go out as the calendar date they are, not as the UTC date of a local midnight.
func TestDaysKeepTheirDate(t *testing.T) {
	vienna, err := time.LoadLocation("Europe/Vienna")
	if err != nil {
		t.Fatal(err)
	}
	for _, day := range []string{"2026-03-29", "2026-03-30", "2026-10-25", "2026-10-26", "2026-12-31", "2027-01-01"} {
		midnight, err := time.ParseInLocation(time.DateOnly, day, vienna) // the evening before in UTC
		if err != nil {
			t.Fatal(err)
		}
		for what, d := range map[string]any{"a local midnight": dateOf(midnight), "a date": dayDate(day)} {
			got, err := json.Marshal(d)
			if err != nil || string(got) != `"`+day+`"` {
				t.Errorf("%s, %s: sent as %s (%v)", day, what, got, err)
			}
		}
	}
}
