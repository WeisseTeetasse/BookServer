package hardcover

import "testing"

// Rule: a drain compares each due book once and takes it off the queue
// when nothing is left to push, whatever text form its queued_at has.
//
// The books_sync_link trigger writes SQLite's own time text
// ("YYYY-MM-DD HH:MM:SS.SSS", always three digits), while Go writes
// "... HH:MM:SS.999999999 +0000 UTC" (trailing zeros dropped). A value read
// back into a time.Time and written again as a parameter no longer equals
// the stored text when the milliseconds end in 0, so the queue row was never
// deleted and the drain went round the same book up to 1000 times
// (publishing a "hardcover" event each round). This was the cause of the
// flaky "queue not emptied" in TestSyncEndToEnd.
func TestDrainRemovesTriggerQueuedBook(t *testing.T) {
	for _, stamp := range []string{
		"2026-12-17 10:00:00.120", // milliseconds ending in 0
		"2026-12-17 10:00:00.000", // whole second
		"2026-12-17 10:00:00.123",
	} {
		t.Run(stamp, func(t *testing.T) {
			f := newSyncFixture(t)
			f.book(t, 1, 100) // the link trigger queues it
			// Pin the trigger's text form to a known value in the past.
			if _, err := f.st.W.Exec(`UPDATE hc_sync_queue SET queued_at = ?, next_at = ? WHERE book_id = 1`,
				stamp, stamp); err != nil {
				t.Fatal(err)
			}
			_, _, events, cancel := f.svc.Events.Subscribe(f.svc.Events.LastID())
			defer cancel()

			f.drain(t)

			var queued int
			_ = f.st.R.QueryRow(`SELECT count(*) FROM hc_sync_queue`).Scan(&queued)
			if queued != 0 {
				t.Errorf("queue not emptied after one drain: %d row(s) left", queued)
			}
			// Each drain round that compared something ends with one plain
			// {"what":"sync"} event.
			rounds := 0
			for len(events) > 0 {
				if ev := <-events; ev.Name == "hardcover" && string(ev.Data) == `{"what":"sync"}` {
					rounds++
				}
			}
			if rounds != 1 {
				t.Errorf("one queued book took %d drain rounds, want 1", rounds)
			}
			if ub := f.remote(100); ub == nil || ub.Status != 1 {
				t.Errorf("linked book not on Hardcover as want-to-read: %+v", ub)
			}
		})
	}
}
