package content

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/events"
	"bookserver/internal/jobs"
	"bookserver/internal/store"
)

// KindIndex is the job kind that reads books' text into the index.
const KindIndex = "contentindex"

// Service keeps the content index in step with the library, like the
// KEPUB service: it checks every book at start and the books named by
// library events, and queues an index job for new or changed EPUBs.
type Service struct {
	Store  *store.Store
	Paths  config.Paths
	Jobs   *jobs.Manager
	Events *events.Broker
	Index  *Index

	mu      sync.Mutex
	pending map[int64]bool
	removed map[int64]bool
	kick    chan struct{}

	// storing, if set, runs in a job after it read a book and before its
	// text goes into the index. Tests use it to hold a job right there.
	storing func(bookID int64)
}

// Kind is the job kind to register as KindIndex. One job at a time: two that
// read the same book could store the text of its old file over the new one's.
func (s *Service) Kind() jobs.Kind {
	return jobs.Kind{Title: "Index book text", Run: s.run, Lane: KindIndex}
}

type jobParams struct {
	BookIDs []int64 `json:"bookIds"`
}

// Start runs until ctx ends.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	s.pending, s.removed = map[int64]bool{}, map[int64]bool{}
	s.kick = make(chan struct{}, 1)
	s.mu.Unlock()

	go s.watch(ctx)
	s.checkAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.kick:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second): // imports publish books in small groups
		}
		s.mu.Lock()
		ids := make([]int64, 0, len(s.pending))
		for id := range s.pending {
			ids = append(ids, id)
		}
		gone := make([]int64, 0, len(s.removed))
		for id := range s.removed {
			gone = append(gone, id)
		}
		s.pending, s.removed = map[int64]bool{}, map[int64]bool{}
		s.mu.Unlock()
		if len(gone) > 0 {
			if err := s.Index.Remove(ctx, gone...); err != nil && ctx.Err() == nil {
				slog.Error("Could not take removed books out of the text index", "code", "SRC-903", "err", err)
			}
		}
		if err := s.enqueueStale(ctx, ids); err != nil && ctx.Err() == nil {
			slog.Error("Could not check which books need their text indexed", "code", "SRC-902", "err", err)
		}
	}
}

func (s *Service) checkAll(ctx context.Context) {
	ids, err := s.Store.BookIDs(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("Could not list the books for the text index", "code", "SRC-901", "err", err)
		}
		return
	}
	// Books the library no longer has.
	if states, err := s.Index.States(ctx); err == nil {
		have := map[int64]bool{}
		for _, id := range ids {
			have[id] = true
		}
		var gone []int64
		for id := range states {
			if !have[id] {
				gone = append(gone, id)
			}
		}
		if len(gone) > 0 {
			_ = s.Index.Remove(ctx, gone...)
		}
	}
	s.check(ids, nil)
}

func (s *Service) check(ids, removed []int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		return
	}
	for _, id := range ids {
		s.pending[id] = true
	}
	for _, id := range removed {
		delete(s.pending, id)
		s.removed[id] = true
	}
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *Service) watch(ctx context.Context) {
	for ctx.Err() == nil {
		_, _, ch, cancel := s.Events.Subscribe(0)
		func() {
			defer cancel()
			for {
				select {
				case <-ctx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					if ev.Name != "library" {
						continue
					}
					var le struct {
						Action  string  `json:"action"`
						BookIDs []int64 `json:"bookIds"`
					}
					if json.Unmarshal(ev.Data, &le) != nil {
						continue
					}
					if le.Action == "removed" {
						s.check(nil, le.BookIDs)
					} else {
						s.check(le.BookIDs, nil)
					}
				}
			}
		}()
		if ctx.Err() == nil {
			s.checkAll(ctx) // fell behind: check everything
		}
	}
}

// stale reports whether a book's text index is missing or out of date.
func stale(b *store.BookMeta, st BookState, ok bool) bool {
	f, has := b.Files["epub"]
	if !has {
		return false
	}
	return !ok || st.SHA256 != f.SHA256 || st.Version != Version
}

func (s *Service) enqueueStale(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	books, err := s.Store.LoadBookMeta(ctx, ids)
	if err != nil {
		return err
	}
	states, err := s.Index.States(ctx, ids...)
	if err != nil {
		return err
	}
	var todo []int64
	for _, b := range books {
		st, ok := states[b.ID]
		if stale(b, st, ok) {
			todo = append(todo, b.ID)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	title := fmt.Sprintf("Indexing the text of %d books", len(todo))
	if len(todo) == 1 {
		title = "Indexing the text of " + books[0].Title
		for _, b := range books {
			if b.ID == todo[0] {
				title = "Indexing the text of " + b.Title
			}
		}
	}
	_, err = s.Jobs.Enqueue(ctx, KindIndex, title, jobParams{BookIDs: todo})
	return err
}

// Reindex queues every book again (after a change to the extraction).
func (s *Service) Reindex(ctx context.Context) error {
	ids, err := s.Store.BookIDs(ctx)
	if err != nil {
		return err
	}
	_, err = s.Jobs.Enqueue(ctx, KindIndex, fmt.Sprintf("Indexing the text of %d books", len(ids)), jobParams{BookIDs: ids})
	return err
}

// run is the index job; books already current are skipped, so it is safe
// to repeat.
func (s *Service) run(ctx context.Context, r *jobs.Run) (any, error) {
	var p jobParams
	if err := r.Decode(&p); err != nil {
		return nil, fmt.Errorf("bad params: %w", err)
	}
	type result struct {
		Indexed int      `json:"indexed"`
		Failed  []string `json:"failed"`
	}
	res := result{Failed: []string{}}
	states, err := s.Index.States(ctx, p.BookIDs...)
	if err != nil {
		return res, err
	}
	for i, id := range p.BookIDs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		books, err := s.Store.LoadBookMeta(ctx, []int64{id})
		if err != nil {
			return res, err
		}
		if len(books) == 0 {
			continue
		}
		b := books[0]
		st, ok := states[id]
		if !stale(b, st, ok) && len(p.BookIDs) > 1 {
			continue
		}
		r.Progress(float64(i)/float64(len(p.BookIDs)), fmt.Sprintf("%d of %d: %s", i+1, len(p.BookIDs), b.Title))
		f := b.Files["epub"]
		pages, xerr := Extract(filepath.Join(s.Paths.Root, f.Path))
		if s.storing != nil {
			s.storing(id)
		}
		if err := s.Index.Put(ctx, id, f.SHA256, pages, xerr); err != nil {
			return res, err
		}
		// A book deleted since it was loaded may have been taken out of the
		// index before the Put above brought it back. Looking after the Put
		// misses none: a later deletion is taken out by Start.
		if books, err = s.Store.LoadBookMeta(ctx, []int64{id}); err != nil {
			return res, err
		}
		if len(books) == 0 {
			if err := s.Index.Remove(ctx, id); err != nil {
				return res, err
			}
			continue
		}
		if xerr != nil {
			slog.Warn("Could not read the text of "+b.Title, "code", "SRC-101", "bookId", b.ID, "err", xerr)
			res.Failed = append(res.Failed, b.Title)
		} else {
			res.Indexed++
		}
	}
	if len(p.BookIDs) > 20 {
		if err := s.Index.Optimize(ctx); err != nil {
			slog.Warn("Could not compact the text index", "code", "SRC-102", "err", err)
		}
	}
	msg := fmt.Sprintf("%d indexed", res.Indexed)
	if len(res.Failed) > 0 {
		msg += fmt.Sprintf(", %d could not be read", len(res.Failed))
	}
	r.Progress(1, msg)
	slog.Info("Indexed the text of "+fmt.Sprint(res.Indexed)+" books", "code", "SRC-100", "failed", len(res.Failed))
	return res, nil
}

// ---- searching ----

// Status says how much of the library the index covers.
type Status struct {
	Books   int // in the library with an EPUB
	Indexed int // of those, indexed (read or failed)
	Stats
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	var st Status
	var err error
	if st.Stats, err = s.Index.Stats(ctx); err != nil {
		return st, err
	}
	if err := s.Store.R.QueryRowContext(ctx, `SELECT COUNT(DISTINCT book_id) FROM book_files WHERE format = 'epub'`).Scan(&st.Books); err != nil {
		return st, err
	}
	st.Indexed = min(st.Stats.Books, st.Books)
	return st, nil
}

// BookResult is one book found by text.
type BookResult struct {
	BookID   int64
	Pages    int // pages (chapters) with matches
	Snippets []Snippet
}

// Search finds books whose text matches, best first, with up to two
// snippets each from their best pages. A word being typed that is on most
// pages is taken whole (see Index.Settle).
func (s *Service) Search(ctx context.Context, q string, offset, limit int) ([]BookResult, int, error) {
	pq, err := s.Index.Settle(ctx, ParseQuery(q))
	if err != nil {
		return nil, 0, err
	}
	hits, err := s.Index.Books(ctx, pq)
	if err != nil {
		return nil, 0, err
	}
	total := len(hits)
	offset, limit = max(offset, 0), max(limit, 0)
	if offset >= total {
		return []BookResult{}, total, nil
	}
	hits = hits[offset:min(total, offset+limit)]
	ids := make([]int64, len(hits))
	var pages []PageHit // copies: hits are shared
	for i, h := range hits {
		ids[i] = h.BookID
		pages = append(pages, h.Pages...)
	}
	if err := s.Index.Titles(ctx, pages); err != nil {
		return nil, 0, err
	}
	metas, err := s.Store.LoadBookMeta(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	paths, readable := map[int64]string{}, map[int64]bool{}
	for _, m := range metas {
		if f, ok := m.Files["epub"]; ok {
			paths[m.ID] = filepath.Join(s.Paths.Root, f.Path)
		}
		_, readable[m.ID] = m.Files["kepub"]
	}
	out := make([]BookResult, len(hits))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	at := 0
	for i, h := range hits {
		ps := pages[at : at+len(h.Pages)]
		at += len(h.Pages)
		out[i] = BookResult{BookID: h.BookID, Pages: h.Count, Snippets: []Snippet{}}
		p := paths[h.BookID]
		if p == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			// Best pages first; one snippet from each of the two best.
			ss, _, err := Snippets(ctx, p, pq, ps, SnippetOpts{Limit: 2, PerPage: 1, Places: readable[h.BookID]})
			if err == nil {
				out[i].Snippets = ss
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// SearchBook finds every passage of one book that matches, in reading
// order, up to limit; it also returns how many matches there are. A word
// being typed is read as in Search.
func (s *Service) SearchBook(ctx context.Context, bookID int64, q string, limit int) ([]Snippet, int, error) {
	pq, err := s.Index.Settle(ctx, ParseQuery(q))
	if err != nil {
		return []Snippet{}, 0, err
	}
	pages, err := s.Index.BookPages(ctx, bookID, pq)
	if err != nil || len(pages) == 0 {
		return []Snippet{}, 0, err
	}
	metas, err := s.Store.LoadBookMeta(ctx, []int64{bookID})
	if err != nil || len(metas) == 0 {
		return []Snippet{}, 0, err
	}
	f, ok := metas[0].Files["epub"]
	if !ok {
		return []Snippet{}, 0, nil
	}
	_, readable := metas[0].Files["kepub"]
	ss, n, err := Snippets(ctx, filepath.Join(s.Paths.Root, f.Path), pq, pages,
		SnippetOpts{Limit: limit, PerPage: limit, InOrder: true, Count: true, Places: readable})
	if ss == nil {
		ss = []Snippet{}
	}
	return ss, n, err
}

// Indexed reports whether a book's text is in the index.
func (s *Service) Indexed(ctx context.Context, bookID int64) (bool, error) {
	states, err := s.Index.States(ctx, bookID)
	if err != nil {
		return false, err
	}
	st, ok := states[bookID]
	return ok && st.Error == "", nil
}
