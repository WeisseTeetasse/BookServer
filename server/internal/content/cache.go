package content

import (
	"sync"
	"time"
)

// bookCache keeps the last few ranked book lists for a short while, so
// "show more" (the next books of the same query) does not search again.
// An entry is good only for the index generation it was read at.
type bookCache struct {
	mu      sync.Mutex
	entries []cacheEntry // newest last
}

type cacheEntry struct {
	expr string
	gen  uint64
	at   time.Time
	hits []BookHit
}

const (
	cacheTTL  = 2 * time.Minute
	cacheKeep = 4
)

func (c *bookCache) get(expr string, gen uint64, now time.Time) ([]BookHit, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.entries {
		if e.expr == expr && e.gen == gen && now.Sub(e.at) < cacheTTL {
			return e.hits, true
		}
	}
	return nil, false
}

func (c *bookCache) put(expr string, gen uint64, now time.Time, hits []BookHit) {
	c.mu.Lock()
	defer c.mu.Unlock()
	keep := make([]cacheEntry, 0, cacheKeep+1)
	for _, e := range c.entries {
		if e.expr != expr && e.gen == gen && now.Sub(e.at) < cacheTTL {
			keep = append(keep, e)
		}
	}
	keep = append(keep, cacheEntry{expr, gen, now, hits})
	if len(keep) > cacheKeep {
		keep = keep[len(keep)-cacheKeep:]
	}
	c.entries = keep
}
