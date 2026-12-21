package hardcover

import (
	"context"
	"testing"
)

func TestShelfRemoval(t *testing.T) {
	f := newSyncFixture(t)
	f.shelve(t, 100, hcEntry{status: 1, at: t0})
	execSQL(t, f.st, `INSERT INTO hc_removals(hc_book_id,title,queued_at,next_at) VALUES (100,'Book',?1,?1)`, t0)
	hc, _, err := f.svc.OneSided(context.Background(), 10)
	if err != nil || len(hc) > 0 {
		t.Fatal(hc, err)
	}
	f.drain(t)
	if f.remote(100) != nil || count(t, f.st, "SELECT count(*) FROM hc_removals") != 0 || count(t, f.st, "SELECT count(*) FROM hc_user_books WHERE hc_book_id=100") != 0 {
		t.Fatal("removal incomplete")
	}
	execSQL(t, f.st, `INSERT INTO hc_removals(hc_book_id,title,queued_at,next_at) VALUES (101,'Book',?1,?1)`, t0)
	f.linked(t, 2, 101, 200)
	if count(t, f.st, "SELECT count(*) FROM hc_removals") != 0 {
		t.Fatal("relinked removal")
	}
}

func TestShelfRemovalRetry(t *testing.T) {
	f := newSyncFixture(t)
	f.shelve(t, 100, hcEntry{status: 1, at: t0})
	execSQL(t, f.st, `INSERT INTO hc_removals(hc_book_id,title,queued_at,next_at) VALUES (100,'Book',?1,?1)`, t0)
	f.gate.Replace(func(op string, _ map[string]any) (string, bool) {
		return `{"errors":[{"message":"busy"}]}`, op == "BookServerDeleteUserBook"
	})
	f.drain(t)
	if count(t, f.st, "SELECT count(*) FROM hc_removals WHERE attempts=1 AND last_error IS NOT NULL") != 1 {
		t.Fatal("missing retry")
	}
	f.gate.Replace(nil)
	execSQL(t, f.st, "UPDATE hc_removals SET next_at=?", t0)
	f.drain(t)
	if f.remote(100) != nil {
		t.Fatal("retry failed")
	}
}
