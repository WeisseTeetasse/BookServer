package epub

import (
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"bookserver/internal/epub/epubtest"
)

func cacheBook(t *testing.T, dir, name, text string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, epubtest.Make(epubtest.Book{Title: text, Extra: text}), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func mustGet(t *testing.T, c *Cache, p string) (*Book, func()) {
	t.Helper()
	b, release, err := c.Get(p)
	if err != nil {
		t.Fatal(err)
	}
	return b, release
}

// readable says whether the book's zip is still open.
func readable(b *Book) bool {
	e, ok := b.Entry("OEBPS/text.xhtml")
	if !ok {
		return false
	}
	rc, err := e.Open()
	if err != nil {
		return false
	}
	defer rc.Close()
	_, err = io.ReadAll(rc)
	return err == nil
}

func TestCacheKeepsTheLastUsed(t *testing.T) {
	dir := t.TempDir()
	c := NewCache(2, time.Hour)
	defer c.Close()
	a, b, d := cacheBook(t, dir, "a", "a"), cacheBook(t, dir, "b", "b"), cacheBook(t, dir, "d", "d")

	first, rel := mustGet(t, c, a)
	rel()
	rel() // twice does no harm
	again, rel := mustGet(t, c, a)
	rel()
	if again != first {
		t.Error("the same book was opened twice")
	}
	second, rel := mustGet(t, c, b)
	rel()
	_, rel = mustGet(t, c, a) // a is now the last used, so b goes
	rel()
	_, rel = mustGet(t, c, d)
	rel()
	if c.Len() != 2 {
		t.Errorf("%d books held, want 2", c.Len())
	}
	if readable(second) {
		t.Error("the least recently used book should be closed")
	}
	if !readable(first) {
		t.Error("the recently used book was closed")
	}
}

func TestCacheDoesNotCloseABookInUse(t *testing.T) {
	dir := t.TempDir()
	c := NewCache(1, time.Hour)
	defer c.Close()
	a, relA := mustGet(t, c, cacheBook(t, dir, "a", "a"))
	_, relB := mustGet(t, c, cacheBook(t, dir, "b", "b")) // pushes a out
	relB()
	if !readable(a) {
		t.Fatal("closed while being read")
	}
	relA()
	if readable(a) {
		t.Error("not closed after the last reader")
	}
}

func TestCacheClosesReplacedAndDeletedBooks(t *testing.T) {
	dir := t.TempDir()
	c := NewCache(4, time.Hour)
	defer c.Close()
	pa, pb, pc := cacheBook(t, dir, "a", "a"), cacheBook(t, dir, "b", "b"), cacheBook(t, dir, "c", "c")
	a, rel := mustGet(t, c, pa)
	rel()
	b, rel := mustGet(t, c, pb)
	rel()
	kept, rel := mustGet(t, c, pc)
	rel()

	c.Check()
	if c.Len() != 3 {
		t.Fatalf("Check dropped unchanged books: %d left", c.Len())
	}
	if err := os.Remove(pa); err != nil {
		t.Fatal(err)
	}
	next := cacheBook(t, dir, "new", "replaced with something longer")
	if err := os.Rename(next, pb); err != nil {
		t.Fatal(err)
	}
	c.Check()
	if c.Len() != 1 || readable(a) || readable(b) || !readable(kept) {
		t.Errorf("after delete and replace: %d held, a %v, b %v, c %v", c.Len(), readable(a), readable(b), readable(kept))
	}
	if _, _, err := c.Get(pa); !os.IsNotExist(err) {
		t.Errorf("a deleted book: %v", err)
	}

	// Get itself notices a replaced file, without Check.
	before, rel := mustGet(t, c, pb)
	rel()
	if err := os.Rename(cacheBook(t, dir, "new2", "and once more, different"), pb); err != nil {
		t.Fatal(err)
	}
	after, rel := mustGet(t, c, pb)
	rel()
	if before == after || readable(before) || !readable(after) {
		t.Error("the old file was still served after a replacement")
	}
}

func TestCacheSweepsIdleBooks(t *testing.T) {
	dir := t.TempDir()
	c := NewCache(4, 10*time.Minute)
	defer c.Close()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }

	idle, rel := mustGet(t, c, cacheBook(t, dir, "idle", "i"))
	rel()
	busy, relBusy := mustGet(t, c, cacheBook(t, dir, "busy", "b"))
	now = now.Add(9 * time.Minute)
	c.Sweep()
	if !readable(idle) {
		t.Fatal("closed before ten minutes")
	}
	now = now.Add(time.Minute)
	c.Sweep()
	if readable(idle) || !readable(busy) || c.Len() != 1 {
		t.Errorf("after ten minutes: idle %v, busy %v, %d held", readable(idle), readable(busy), c.Len())
	}
	// The ten minutes count from when it was last given back.
	relBusy()
	now = now.Add(9 * time.Minute)
	c.Sweep()
	if !readable(busy) {
		t.Error("closed less than ten minutes after its last use")
	}
}

func TestCacheFailuresAndClose(t *testing.T) {
	dir := t.TempDir()
	c := NewCache(4, time.Hour)
	bad := filepath.Join(dir, "bad")
	os.WriteFile(bad, []byte("not a zip"), 0o644)
	if _, _, err := c.Get(bad); err == nil {
		t.Fatal("a broken file opened")
	}
	if c.Len() != 0 {
		t.Error("the failure stayed in the cache")
	}
	good := cacheBook(t, dir, "good", "g")
	b, rel := mustGet(t, c, good)
	rel()
	c.Close()
	if readable(b) {
		t.Error("Close left a book open")
	}
	if _, _, err := c.Get(good); err == nil {
		t.Error("Get after Close")
	}
}

func TestCacheManyReadersAtOnce(t *testing.T) {
	dir := t.TempDir()
	c := NewCache(2, time.Hour)
	defer c.Close()
	paths := []string{cacheBook(t, dir, "a", "a"), cacheBook(t, dir, "b", "b"), cacheBook(t, dir, "d", "d")}
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, release, err := c.Get(paths[i%len(paths)])
			if err != nil {
				t.Error(err)
				return
			}
			defer release()
			if !readable(b) {
				t.Error("a book in use was closed")
			}
			if i%10 == 0 {
				c.Check()
			}
		}()
	}
	wg.Wait()
	if c.Len() > 2 {
		t.Errorf("%d books held", c.Len())
	}
}
