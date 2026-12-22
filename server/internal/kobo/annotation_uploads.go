package kobo

import (
	"context"
	"encoding/json"
	"sync"
)

// A list of highlights fetched from Kobo's cloud describes the moment it was
// asked for. A Kobo can upload a new highlight, or delete one, while the
// answer is on its way, or its upload can still be on its way to the cloud
// when we ask. Such a list must not count as the complete set: the new
// highlight would go to the trash and the deleted one would come back. So
// every upload is counted per book, from before it is stored here until the
// cloud has answered it, and a list is only taken as complete when no
// upload of its book overlaps with it.

type bookUploads struct {
	mu      sync.Mutex // also held while a list is stored
	started int        // uploads ever begun
	running int        // of those, not finished
}

// listMark is the state of a book's uploads when a list was asked for.
type listMark struct {
	started int
	quiet   bool // no upload was running
}

func (s *Service) uploadsOf(bookID int64) *bookUploads {
	u, _ := s.uploads.LoadOrStore(bookID, &bookUploads{})
	return u.(*bookUploads)
}

// beginUpload counts an upload of the book's highlights; call it before
// anything is stored, and what it returns when the upload is through.
func (s *Service) beginUpload(bookID int64) (end func()) {
	u := s.uploadsOf(bookID)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.started++
	u.running++
	return func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.running--
	}
}

// askList is to be called right before a list is asked for.
func (s *Service) askList(bookID int64) listMark {
	u := s.uploadsOf(bookID)
	u.mu.Lock()
	defer u.mu.Unlock()
	return listMark{started: u.started, quiet: u.running == 0}
}

// keepList stores a list from Kobo's cloud; complete: it is the book's whole
// set. current is false when an upload overlapped with it: then it was only
// merged, and the book needs to be copied again.
func (s *Service) keepList(ctx context.Context, dev Device, bookID int64, raws []json.RawMessage, complete bool, asked listMark) (n int, current bool, err error) {
	u := s.uploadsOf(bookID)
	u.mu.Lock() // a new upload waits until the list is stored
	defer u.mu.Unlock()
	switch {
	case !asked.quiet || u.started != asked.started:
		n, err = s.Highlights.MergeFromKobo(ctx, dev.ID, bookID, raws)
		return n, false, err
	case complete:
		n, err = s.Highlights.ReplaceFromKobo(ctx, dev.ID, bookID, raws)
	default:
		n, err = s.Highlights.FromKobo(ctx, dev.ID, bookID, raws)
	}
	return n, true, err
}
