package review

import (
	"context"
	"testing"
	"time"

	"bookserver/internal/store"
)

// A rating prompt goes away when the book is rated elsewhere or is not read
// any more; a rating from before the prompt (a reread) does not settle it.
func TestCloseRated(t *testing.T) {
	ctx := context.Background()
	read, reading := "read", "reading"
	four, none := 4.0, 0.0
	for _, c := range []struct {
		name   string
		before *store.ReadingUpdate
		after  store.ReadingUpdate
		stays  bool
	}{
		{"untouched", nil, store.ReadingUpdate{}, true},
		{"rated elsewhere", nil, store.ReadingUpdate{Rating: &four}, false},
		{"rating removed", &store.ReadingUpdate{Rating: &four}, store.ReadingUpdate{Rating: &none}, true},
		{"rated before finishing again", &store.ReadingUpdate{Rating: &four}, store.ReadingUpdate{}, true},
		{"reading again", nil, store.ReadingUpdate{Status: &reading}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			const id = 1
			set := func(u store.ReadingUpdate) {
				if err := e.st.UpdateReadingState(ctx, id, u, time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
			}
			if c.before != nil {
				set(*c.before)
			}
			set(store.ReadingUpdate{Status: &read})
			if _, err := e.q.Add(ctx, Item{Kind: KindRate, BookID: id}); err != nil {
				t.Fatal(err)
			}
			set(c.after)
			e.q.CloseRated(ctx, id)
			items := e.items(t)
			if (len(items) == 1) != c.stays {
				t.Fatalf("%d items, stays = %v", len(items), c.stays)
			}
			n := e.notified()
			if last := n[len(n)-1].action; (last == "resolved") == c.stays {
				t.Fatalf("events: %v", n)
			}
		})
	}
}
