package epub

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"time"
)

// Keeping the books a reader is using open: reading a zip's list and the
// package document once per book, not once per picture.

// Cache holds the last few used books open. The zero value is not ready;
// use NewCache.
type Cache struct {
	max  int
	idle time.Duration
	now  func() time.Time

	mu      sync.Mutex
	entries []*cached // least recently used first
	closed  bool
}

type cached struct {
	path  string
	ready chan struct{} // closed once book or err is set
	book  *Book
	info  os.FileInfo // of the file that was opened
	err   error
	refs  int
	used  time.Time
	gone  bool // no longer in the cache: the last user closes it
}

var errCacheClosed = errors.New("the book cache is closed")

// NewCache keeps at most max books open, each until it was not used for idle.
func NewCache(max int, idle time.Duration) *Cache {
	return &Cache{max: max, idle: idle, now: time.Now}
}

// Get returns the open book at path. The caller must call release when done
// with it (and with everything read from it); until then it stays open, even
// if the cache lets it go.
func (c *Cache) Get(path string) (b *Book, release func(), err error) {
	info, err := os.Stat(path)
	if err != nil {
		c.Drop(path)
		return nil, nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, nil, errCacheClosed
	}
	var e *cached
	for i, have := range c.entries {
		if have.path != path {
			continue
		}
		c.entries = slices.Delete(c.entries, i, i+1)
		if have.info != nil && !sameFile(have.info, info) {
			c.letGo(have) // another file under the same name
		} else {
			e = have
		}
		break
	}
	open := e == nil
	if open {
		e = &cached{path: path, info: info, ready: make(chan struct{})}
	}
	e.refs++
	e.used = c.now()
	c.entries = append(c.entries, e)
	for len(c.entries) > c.max {
		c.letGo(c.entries[0])
		c.entries = slices.Delete(c.entries, 0, 1)
	}
	c.mu.Unlock()

	if open {
		e.book, e.err = Open(path)
		close(e.ready)
	}
	<-e.ready
	var once sync.Once
	release = func() {
		once.Do(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			e.refs--
			e.used = c.now()
			if e.gone && e.refs == 0 {
				e.close()
			}
		})
	}
	if e.err != nil {
		release()
		c.forget(e)
		return nil, nil, e.err
	}
	return e.book, release, nil
}

func sameFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// letGo marks an entry that was taken out of the list; c.mu is held.
func (c *Cache) letGo(e *cached) {
	e.gone = true
	if e.refs == 0 {
		e.close()
	}
}

// close runs once: an entry nobody uses is ready, since its opener holds a
// reference until it is.
func (e *cached) close() {
	if e.book != nil {
		e.book.Close()
		e.book = nil
	}
}

// forget takes out an entry that could not be opened.
func (c *Cache) forget(e *cached) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := slices.Index(c.entries, e); i >= 0 {
		c.entries = slices.Delete(c.entries, i, i+1)
		e.gone = true
	}
}

// drop takes out the entries that match.
func (c *Cache) drop(match func(*cached) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = slices.DeleteFunc(c.entries, func(e *cached) bool {
		if !match(e) {
			return false
		}
		c.letGo(e)
		return true
	})
}

// Drop closes the book at path (once nobody reads it any more).
func (c *Cache) Drop(path string) {
	c.drop(func(e *cached) bool { return e.path == path })
}

// Check closes the books whose file was replaced or deleted, so that it
// does not stay on the disk.
func (c *Cache) Check() {
	c.drop(func(e *cached) bool {
		info, err := os.Stat(e.path)
		return err != nil || !sameFile(e.info, info)
	})
}

// Sweep closes the books not used for the idle time.
func (c *Cache) Sweep() {
	now := c.now()
	c.drop(func(e *cached) bool { return e.refs == 0 && now.Sub(e.used) >= c.idle })
}

// Len is the number of books held.
func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// Close closes every book; Get fails from then on.
func (c *Cache) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.drop(func(*cached) bool { return true })
}

// Run sweeps until ctx ends, then closes the cache.
func (c *Cache) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			c.Close()
			return
		case <-t.C:
			c.Sweep()
		}
	}
}
