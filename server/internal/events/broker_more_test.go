package events

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

func recv(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("channel closed")
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	return Event{}
}

// Replay is exact: the events after lastID, in order, with their names and
// JSON data; an up-to-date or zero lastID replays nothing and needs no
// resync; the oldest event still in the ring is the resync boundary; an id
// from an earlier run (lower than this run's first) asks for a resync.
func TestReplayIsExact(t *testing.T) {
	b := NewBroker()
	var ids []int64
	for i := 1; i <= 10; i++ {
		b.Publish(fmt.Sprint("e", i), map[string]int{"n": i})
		ids = append(ids, b.LastID())
	}
	replay, resync, _, cancel := b.Subscribe(ids[3])
	defer cancel()
	if resync || len(replay) != 6 {
		t.Fatalf("replay %d events, resync %v; want 6", len(replay), resync)
	}
	for i, ev := range replay {
		n := i + 5
		var data map[string]int
		if ev.ID != ids[n-1] || ev.Name != fmt.Sprint("e", n) || json.Unmarshal(ev.Data, &data) != nil || data["n"] != n {
			t.Fatalf("replay[%d] = %+v (%s), want e%d", i, ev, ev.Data, n)
		}
	}
	for _, last := range []int64{0, b.LastID()} {
		replay, resync, _, c := b.Subscribe(last)
		c()
		if resync || len(replay) != 0 {
			t.Fatalf("lastID %d: replay %d, resync %v", last, len(replay), resync)
		}
	}

	// Fill the ring past its size: the oldest kept event is the boundary.
	start := b.LastID()
	for i := 0; i < ringSize+5; i++ {
		b.Publish("x", i)
	}
	oldest := start + 6 // events start+1 .. start+5 fell out
	replay, resync, _, c1 := b.Subscribe(oldest - 1)
	c1()
	if resync || len(replay) != ringSize || replay[0].ID != oldest || replay[len(replay)-1].ID != b.LastID() {
		t.Fatalf("from the oldest kept event: %d events, resync %v", len(replay), resync)
	}
	_, resync, _, c2 := b.Subscribe(oldest - 2)
	c2()
	if !resync {
		t.Fatal("an event that fell out of the ring must lead to a resync")
	}
	// Ids start at the boot time in ms: an id from before this broker existed.
	_, resync, _, c3 := NewBroker().Subscribe(time.Now().Add(-time.Hour).UnixMilli())
	c3()
	if !resync {
		t.Fatal("an id from an earlier run must lead to a resync")
	}
}

// Live events reach every subscriber in order; cancel closes the channel,
// may be called twice, and later events are not sent to it.
func TestLiveDeliveryAndCancel(t *testing.T) {
	b := NewBroker()
	_, _, ch1, cancel1 := b.Subscribe(0)
	_, _, ch2, cancel2 := b.Subscribe(0)
	defer cancel2()
	b.Publish("library", map[string]any{"action": "added", "bookIds": []int64{1, 2}})
	b.Publish("job", map[string]any{"id": 7})
	for _, ch := range []<-chan Event{ch1, ch2} {
		a, c := recv(t, ch), recv(t, ch)
		if a.Name != "library" || string(a.Data) != `{"action":"added","bookIds":[1,2]}` || c.Name != "job" || c.ID != a.ID+1 {
			t.Fatalf("got %+v then %+v", a, c)
		}
	}
	cancel1()
	cancel1()
	if _, ok := <-ch1; ok {
		t.Fatal("channel open after cancel")
	}
	b.Publish("after", 1)
	if ev := recv(t, ch2); ev.Name != "after" {
		t.Fatalf("other subscriber got %+v", ev)
	}
	// A payload that cannot be marshalled is not sent and uses no id.
	before := b.LastID()
	b.Publish("bad", func() {})
	if b.LastID() != before {
		t.Fatal("an unsendable event took an id")
	}
	select {
	case ev := <-ch2:
		t.Fatalf("unsendable event delivered: %+v", ev)
	default:
	}
}

// Ids strictly increase across concurrent publishers: every subscriber
// sees each event once, in increasing id order without gaps.
func TestConcurrentPublishersKeepOrder(t *testing.T) {
	b := NewBroker()
	const publishers, each = 8, 100 // 800 events: below one subscriber buffer
	first := b.LastID() + 1
	type sub struct {
		ch     <-chan Event
		cancel func()
	}
	var subs []sub
	for i := 0; i < 3; i++ {
		_, _, ch, cancel := b.Subscribe(0)
		subs = append(subs, sub{ch, cancel})
		defer cancel()
	}
	var wg sync.WaitGroup
	results := make([][]int64, len(subs))
	for i, s := range subs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for len(results[i]) < publishers*each {
				ev, ok := <-s.ch
				if !ok {
					return
				}
				results[i] = append(results[i], ev.ID)
			}
		}()
	}
	var pub sync.WaitGroup
	for p := 0; p < publishers; p++ {
		pub.Add(1)
		go func() {
			defer pub.Done()
			for i := 0; i < each; i++ {
				b.Publish("x", map[string]int{"p": p, "i": i})
			}
		}()
	}
	pub.Wait()
	wg.Wait()
	if last := b.LastID(); last != first+publishers*each-1 {
		t.Fatalf("last id %d, want %d", last, first+publishers*each-1)
	}
	for i, ids := range results {
		if len(ids) != publishers*each {
			t.Fatalf("subscriber %d got %d events", i, len(ids))
		}
		for k, id := range ids {
			if id != first+int64(k) {
				t.Fatalf("subscriber %d: event %d has id %d, want %d", i, k, id, first+int64(k))
			}
		}
	}
}

// Reconnecting while events are being published: the replay plus the live
// events give every event after lastID exactly once, in order.
func TestResubscribeDuringPublishing(t *testing.T) {
	b := NewBroker()
	const total = 900
	start := b.LastID()
	done := make(chan struct{})
	var pub sync.WaitGroup
	pub.Add(1)
	go func() {
		defer pub.Done()
		for i := 0; i < total; i++ {
			b.Publish("x", i)
		}
		close(done)
	}()
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for r := 0; r < 8; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Reconnect from whatever was last seen, some events back.
			last := b.LastID() - int64(r*7)
			if last < start {
				last = start
			}
			replay, resync, ch, cancel := b.Subscribe(last)
			defer cancel()
			if resync {
				errs <- fmt.Errorf("reader %d: unexpected resync from %d", r, last)
				return
			}
			want := last + 1
			check := func(ev Event) bool {
				if ev.ID != want {
					errs <- fmt.Errorf("reader %d: got id %d, want %d", r, ev.ID, want)
					return false
				}
				want++
				return true
			}
			for _, ev := range replay {
				if !check(ev) {
					return
				}
			}
			for want <= start+total {
				select {
				case ev, ok := <-ch:
					if !ok {
						errs <- fmt.Errorf("reader %d: dropped", r)
						return
					}
					if !check(ev) {
						return
					}
				case <-time.After(10 * time.Second):
					errs <- fmt.Errorf("reader %d: stuck at %d", r, want)
					return
				}
			}
		}()
	}
	wg.Wait()
	pub.Wait()
	<-done
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// A slow subscriber is dropped without holding up the others: a reader
// that keeps up receives every event while one that never reads is closed.
func TestSlowSubscriberDoesNotBlockOthers(t *testing.T) {
	b := NewBroker()
	_, _, slow, cancelSlow := b.Subscribe(0)
	defer cancelSlow()
	_, _, fast, cancelFast := b.Subscribe(0)
	defer cancelFast()
	const n = subBufSize + 200
	got := make(chan int64)
	go func() {
		for ev := range fast {
			got <- ev.ID
		}
		close(got)
	}()
	first := b.LastID() + 1
	for i := 0; i < n; i++ {
		b.Publish("x", i)
		if id := <-got; id != first+int64(i) {
			t.Fatalf("fast reader got %d, want %d", id, first+int64(i))
		}
	}
	count := 0
	for range slow {
		count++
	}
	if count != subBufSize {
		t.Fatalf("slow reader got %d events before being dropped, want %d", count, subBufSize)
	}
	// Cancelling a dropped subscriber is harmless.
	cancelSlow()
}

// Subscribers counts the listeners currently registered: up on Subscribe,
// down on cancel.
func TestSubscribersCount(t *testing.T) {
	b := NewBroker()
	if n := b.Subscribers(); n != 0 {
		t.Fatalf("new broker: %d subscribers", n)
	}
	_, _, _, c1 := b.Subscribe(0)
	_, _, _, c2 := b.Subscribe(0)
	if n := b.Subscribers(); n != 2 {
		t.Fatalf("after two Subscribe: %d", n)
	}
	c1()
	if n := b.Subscribers(); n != 1 {
		t.Fatalf("after one cancel: %d", n)
	}
	c2()
	if n := b.Subscribers(); n != 0 {
		t.Fatalf("after both cancels: %d", n)
	}
}
