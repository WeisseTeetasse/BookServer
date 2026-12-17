package events

import "testing"

// Subscribe(lastID) replays the events after lastID and asks for a resync when they are gone or from another run.
func TestReplayAndResync(t *testing.T) {
	b := NewBroker()
	start := b.LastID()
	b.Publish("a", 1)
	b.Publish("b", 2)
	b.Publish("c", 3)

	replay, resync, _, cancel := b.Subscribe(start + 1)
	defer cancel()
	if resync || len(replay) != 2 || replay[0].Name != "b" {
		t.Fatalf("replay=%v resync=%v", replay, resync)
	}

	for i := 0; i < ringSize+10; i++ {
		b.Publish("x", i)
	}
	_, resync, _, cancel2 := b.Subscribe(start + 1)
	defer cancel2()
	if !resync {
		t.Fatal("expected resync for a gap older than the ring")
	}
	_, resync, _, cancel3 := b.Subscribe(start - 5000)
	defer cancel3()
	if !resync {
		t.Fatal("expected resync for an id from an earlier run")
	}
}

// A subscriber that falls a full buffer behind is dropped (its channel closed after the buffered events).
func TestSlowSubscriberIsDropped(t *testing.T) {
	b := NewBroker()
	_, _, ch, cancel := b.Subscribe(0)
	defer cancel()
	for i := 0; i < subBufSize+1; i++ {
		b.Publish("x", i)
	}
	n := 0
	for range ch {
		n++
	}
	if n != subBufSize {
		t.Fatalf("got %d events before close", n)
	}
}
