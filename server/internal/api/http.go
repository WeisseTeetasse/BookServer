package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"time"

	"bookserver/internal/store/dbq"
)

// Handler returns the API mounted at /api/ (generated routes plus the
// hand-written stream and cover endpoints).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/events", s.streamEvents)
	mux.HandleFunc("GET /api/books/{bookId}/cover", s.bookCover)
	mux.HandleFunc("GET /api/books/{bookId}/files/{format}", s.bookFile)
	mux.HandleFunc("GET /api/reader/{bookId}/files/{sha}/{path...}", s.readerFile)
	mux.HandleFunc("GET /api/openapi.json", s.openapiSpec)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, errBody("no such endpoint: %s %s", r.Method, r.URL.Path))
	})

	strict := NewStrictHandlerWithOptions(s, nil, StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			writeJSON(w, http.StatusBadRequest, errBody("%v", err))
		},
		ResponseErrorHandlerFunc: s.answerError,
	})
	return HandlerWithOptions(strict, StdHTTPServerOptions{
		BaseURL:    "/api",
		BaseRouter: mux,
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			writeJSON(w, http.StatusBadRequest, errBody("%v", err))
		},
	})
}

// answerError writes the answer to an error a handler returned.
func (s *Server) answerError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil && errors.Is(err, r.Context().Err()) {
		// The client went away or cancelled (the page asks a newer
		// question): no failure of the server, and nobody reads an answer.
		slog.Debug(fmt.Sprintf("Request cancelled by the client: %s %s", r.Method, r.URL.Path), "code", "HTTP-901")
		return
	}
	if status, ok := readerStatus(err); ok {
		writeJSON(w, status, errBody("%v", err))
		return
	}
	slog.Error(fmt.Sprintf("The server failed to answer %s %s", r.Method, r.URL.Path), "code", "HTTP-900", "err", err)
	writeJSON(w, http.StatusInternalServerError, errBody("internal error"))
}

// NotifyJob publishes a job change on the event stream. Pass it to jobs.NewManager.
func (s *Server) NotifyJob(j dbq.Job) {
	s.Events.Publish("job", JobEvent{Job: JobFromDB(j)})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) openapiSpec(w http.ResponseWriter, r *http.Request) {
	spec, err := GetSwagger()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errBody("%v", err))
		return
	}
	writeJSON(w, http.StatusOK, spec)
}

// streamEvents serves GET /api/events as Server-Sent Events.
func (s *Server) streamEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	lastID, _ := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	if lastID == 0 {
		lastID, _ = strconv.ParseInt(r.URL.Query().Get("lastEventId"), 10, 64)
	}
	replay, resync, ch, cancel := s.Events.Subscribe(lastID)
	defer cancel()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no") // let nginx pass events through unbuffered
	w.WriteHeader(http.StatusOK)

	// The stream outlives the server's write timeout.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	hello, _ := json.Marshal(HelloEvent{Version: s.Version, LastEventId: s.Events.LastID()})
	fmt.Fprintf(w, "retry: 2000\nevent: hello\ndata: %s\n\n", hello)
	if resync {
		fmt.Fprintf(w, "event: resync\ndata: {}\n\n")
	}
	for _, ev := range replay {
		fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.ID, ev.Name, ev.Data)
	}
	flusher.Flush()

	closing := s.Closing
	if closing == nil {
		closing = context.Background()
	}
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-closing.Done():
			return
		case <-ping.C:
			fmt.Fprint(w, "event: ping\ndata: {}\n\n") // a real event, so clients can watch for it
		case ev, ok := <-ch:
			if !ok {
				return // fell behind; the client reconnects and catches up
			}
			fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.ID, ev.Name, ev.Data)
		}
		flusher.Flush()
	}
}

// bookCover serves GET /api/books/{bookId}/cover?size=small|thumb|full|file.
func (s *Server) bookCover(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("bookId"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("bad book id"))
		return
	}
	size := r.URL.Query().Get("size")
	if size == "" {
		size = "thumb"
	}
	if !slices.Contains([]string{"small", "thumb", "full", "file"}, size) {
		writeJSON(w, http.StatusBadRequest, errBody("size must be small, thumb, full or file"))
		return
	}
	info, err := s.Store.RQ.GetBookCoverInfo(r.Context(), id)
	if err != nil || info.CoverVersion == 0 {
		writeJSON(w, http.StatusNotFound, errBody("no cover"))
		return
	}
	if size == "file" {
		// The file's own cover is kept apart only while another one is shown.
		if m, err := s.Store.RQ.GetBookMetadata(r.Context(), id); err != nil || (m.HcCover == 0 && m.FileCover == 0) {
			size = "full"
		}
	}
	f, err := os.Open(s.Paths.CoverPath(info.Uuid, size))
	standIn := size == "small" && errors.Is(err, fs.ErrNotExist)
	if standIn { // not made yet (covers.FillSmall): the thumbnail for now
		f, err = os.Open(s.Paths.CoverPath(info.Uuid, "thumb"))
	}
	if err != nil {
		writeJSON(w, http.StatusNotFound, errBody("no cover"))
		return
	}
	defer f.Close()
	st, _ := f.Stat()
	if !standIn && r.URL.Query().Get("v") == strconv.FormatInt(info.CoverVersion, 10) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeContent(w, r, "", st.ModTime(), f)
}
