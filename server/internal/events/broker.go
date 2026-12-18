// Package events is the in-process publish/subscribe hub behind the SSE
// stream (GET /api/events). Every event gets an increasing id and is kept in
// a ring buffer, so a client that reconnects with Last-Event-ID gets what it
// missed. If the gap is too old, the client is told to resync instead.
package events

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

type Event struct {
	ID   int64
	Name string
	Data []byte // JSON
}

const (
	ringSize   = 4096
	subBufSize = 1024
)

type Broker struct {
	mu     sync.Mutex
	nextID int64
	ring   []Event // oldest first, at most ringSize
	subs   map[chan Event]struct{}
}

func NewBroker() *Broker {
	// Ids start at the boot time in ms, so ids from an earlier run are lower
	// than anything this run can replay and those clients get a resync.
	return &Broker{nextID: time.Now().UnixMilli(), subs: map[chan Event]struct{}{}}
}

// Publish sends payload (marshalled to JSON) as event name to all subscribers.
func (b *Broker) Publish(name string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		slog.Error(fmt.Sprintf("Could not send a %q live update (a bug in the server)", name), "code", "SYS-901", "err", err)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	ev := Event{ID: b.nextID, Name: name, Data: data}
	if len(b.ring) == ringSize {
		copy(b.ring, b.ring[1:])
		b.ring = b.ring[:ringSize-1]
	}
	b.ring = append(b.ring, ev)
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
			// The client is too slow. Drop it; its EventSource reconnects with
			// Last-Event-ID and catches up from the ring.
			delete(b.subs, ch)
			close(ch)
		}
	}
}

// LastID is the id of the newest event.
func (b *Broker) LastID() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.nextID
}

// Subscribers is how many listeners are registered right now (the SSE
// clients plus the server's own watchers).
func (b *Broker) Subscribers() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}

// Subscribe registers a listener. With lastID > 0 it returns the events after
// lastID to replay first, or resync=true if they are no longer available.
// The channel is closed when the subscriber falls too far behind.
func (b *Broker) Subscribe(lastID int64) (replay []Event, resync bool, ch <-chan Event, cancel func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if lastID > 0 && lastID < b.nextID {
		oldest := b.nextID + 1
		if len(b.ring) > 0 {
			oldest = b.ring[0].ID
		}
		if lastID+1 < oldest {
			resync = true
		} else {
			for _, ev := range b.ring {
				if ev.ID > lastID {
					replay = append(replay, ev)
				}
			}
		}
	} else if lastID > b.nextID {
		resync = true // id from another server run
	}
	c := make(chan Event, subBufSize)
	b.subs[c] = struct{}{}
	return replay, resync, c, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subs[c]; ok {
			delete(b.subs, c)
			close(c)
		}
	}
}
