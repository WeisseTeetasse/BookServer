package reader

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"bookserver/internal/epub"
	"bookserver/internal/readertype"
)

// The open books: enough for the reader on a few devices at once, and closed
// when the reading has stopped.
const (
	keepBooks = 4
	keepIdle  = 10 * time.Minute
)

// fileCache keeps the last books read open.
type fileCache struct {
	once  sync.Once
	cache *epub.Cache
}

func (f *fileCache) books() *epub.Cache {
	f.once.Do(func() { f.cache = epub.NewCache(keepBooks, keepIdle) })
	return f.cache
}

// Start runs in the background until ctx ends: it closes books nobody reads
// any more, and those replaced or deleted.
func (s *Service) Start(ctx context.Context) {
	books := s.files.books()
	done := make(chan struct{})
	go func() { books.Run(ctx); close(done) }()
	s.watch(ctx)
	<-done
}

// watch looks at the open books whenever the library changes: a replaced or
// deleted file must not stay open, as it would stay on the disk.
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
						return // fell behind: subscribe again
					}
					var le struct {
						Action string `json:"action"`
					}
					if ev.Name != "library" || json.Unmarshal(ev.Data, &le) != nil {
						continue
					}
					s.files.books().Check()
				}
			}
		}()
		if ctx.Err() == nil {
			s.files.books().Check()
		}
	}
}

// ServeFile sends one file of a book's KEPUB, found by its path in it. sha is
// the KEPUB's checksum, so an address never changes what it shows. It returns
// an error only when it has written nothing.
func (s *Service) ServeFile(w http.ResponseWriter, r *http.Request, bookID int64, sha, path string) error {
	k, b, release, err := s.open(r.Context(), bookID)
	if err != nil {
		return err
	}
	defer release()
	if sha != k.sha {
		return fmt.Errorf("%w: that is not the current file of book %d", readertype.ErrNotFound, bookID)
	}
	e, ok := b.Entry(path)
	if !ok || e.Script() {
		return fmt.Errorf("%w: book %d has no file %q", readertype.ErrNotFound, bookID, path)
	}

	var body io.Reader
	size := e.Size
	gzipped := false
	if acceptsGzip(r) {
		if gz, n, ok := e.Gzip(); ok {
			body, size, gzipped = gz, n, true
		}
	}
	if body == nil {
		rc, err := e.Open()
		if err != nil {
			return fmt.Errorf("read %s of book %d: %w", path, bookID, err)
		}
		defer rc.Close()
		body = rc
	}

	h := w.Header()
	h.Set("Content-Type", e.MediaType)
	h.Set("Content-Length", strconv.FormatInt(size, 10))
	if gzipped {
		h.Set("Content-Encoding", "gzip")
	}
	h.Set("Vary", "Accept-Encoding")
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	// A book is somebody else's page: it runs nothing.
	h.Set("Content-Security-Policy", "script-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		return nil
	}
	if _, err := io.Copy(w, body); err != nil {
		// The answer is under way; the reader sees it is short.
		slog.Debug(fmt.Sprintf("Sending %s of book %d stopped", path, bookID), "code", "HTTP-902", "err", err)
	}
	return nil
}

// acceptsGzip reports whether the client says it takes gzip.
func acceptsGzip(r *http.Request) bool {
	for _, field := range r.Header.Values("Accept-Encoding") {
		for _, part := range strings.Split(field, ",") {
			name, param, _ := strings.Cut(part, ";")
			if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
				continue
			}
			q, ok := strings.CutPrefix(strings.ReplaceAll(param, " ", ""), "q=")
			if !ok {
				return true
			}
			v, err := strconv.ParseFloat(q, 64)
			return err != nil || v > 0
		}
	}
	return false
}
