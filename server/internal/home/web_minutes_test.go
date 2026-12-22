package home

import (
	"context"
	"testing"
	"time"
)

// Time read in the web reader counts beside the Kobo's, in all reading time
// and on the book's page; looks count in neither.
func TestWebMinutes(t *testing.T) {
	now := time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC)
	s, st := newService(t, now)
	for id := int64(1); id <= 4; id++ {
		addBook(t, s, id, 300, nil)
	}
	mustExec(t, st, `INSERT INTO kobo_reading (book_id, status, spent_minutes, web_minutes, look_minutes, last_modified) VALUES
		(1, 'Reading', 40, 25, 5, ?1), (2, 'Reading', NULL, 12, 0, ?1), (3, '', NULL, 9, 9, ?1), (4, 'Reading', NULL, 0, 0, ?1)`, now)
	got, err := s.Stats(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	if got.KoboMinutesAll != 60+12 {
		t.Errorf("all reading time %d min, want 72", got.KoboMinutesAll)
	}
	for id, want := range map[int64]int{1: 60, 2: 12, 3: 0, 4: 0} {
		b, err := s.BookStats(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if int(b.MinutesSpent) != want {
			t.Errorf("book %d: %d min, want %d", id, b.MinutesSpent, want)
		}
	}
}
