// Command bookserver is the BookServer server: API, background jobs and the
// default web UI in one binary.
package main

import (
	"bookserver/internal/home"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	buildinfo "bookserver"
	"bookserver/internal/api"
	"bookserver/internal/config"
	"bookserver/internal/content"
	"bookserver/internal/covers"
	"bookserver/internal/events"
	"bookserver/internal/hardcover"
	"bookserver/internal/highlights"
	"bookserver/internal/importer"
	"bookserver/internal/jobs"
	"bookserver/internal/kepub"
	"bookserver/internal/kobo"
	"bookserver/internal/logs"
	"bookserver/internal/palette"
	"bookserver/internal/reader"
	"bookserver/internal/review"
	"bookserver/internal/search"
	"bookserver/internal/store"
	"bookserver/internal/webui"
)

// version is the commit this binary was built from, set with -ldflags
// "-X main.version=..."; the release people see is buildinfo.Release.
var version = "dev"

func main() {
	cfg := config.Config{}
	flag.StringVar(&cfg.Addr, "addr", env("BOOKSERVER_ADDR", ":8200"), "listen address")
	flag.StringVar(&cfg.PublicURL, "public-url", env("BOOKSERVER_PUBLIC_URL", ""), `address Kobos reach this server at, e.g. "http://192.0.2.3:8200" (default: worked out from each request)`)
	flag.StringVar(&cfg.DataDir, "data", env("BOOKSERVER_DATA", "./data"), "data directory (database, books, covers)")
	flag.StringVar(&cfg.UIDir, "ui-dir", env("BOOKSERVER_UI_DIR", ""), `serve the UI from this folder instead of the built-in one ("-" = API only)`)
	cors := flag.String("cors", env("BOOKSERVER_CORS", ""), `comma separated origins allowed to use the API from another host ("*" = any)`)
	flag.IntVar(&cfg.Workers, "workers", envInt("BOOKSERVER_WORKERS", 2), "background job workers")
	flag.BoolVar(&cfg.TestServer, "test-server", os.Getenv("BOOKSERVER_TEST_SERVER") != "", "show other icons, to tell this server from the real one")
	debug := flag.Bool("debug", os.Getenv("BOOKSERVER_DEBUG") != "", "debug logging")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		println(buildinfo.Release + "-" + version)
		return
	}
	if *cors != "" {
		cfg.CORSOrigins = strings.Split(*cors, ",")
	}
	logger := logs.New(os.Stderr, *debug)

	if err := run(cfg, logger); err != nil {
		slog.Error("BookServer stopped because of an error", "code", "SYS-900", "err", err)
		os.Exit(1)
	}
}

func run(cfg config.Config, logger *logs.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dataDir, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	unlock, err := lockDataDir(dataDir)
	if err != nil {
		return err
	}
	defer unlock()
	paths := config.NewPaths(dataDir)
	if err := paths.Ensure(); err != nil {
		return err
	}
	st, err := store.Open(ctx, paths.DB)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := logger.LoadLevel(ctx, st); err != nil {
		return err
	}

	closing, beginClose := context.WithCancel(context.Background())
	defer beginClose()
	broker := events.NewBroker()
	srv := &api.Server{Store: st, Events: broker, Paths: paths, Version: version, StartedAt: time.Now().UTC(), Closing: closing, Log: logger}
	// The app's copy of the log; stops last, after jobs and requests, so
	// their final lines are saved too.
	sinkCtx, stopSink := context.WithCancel(context.Background())
	sinkDone := make(chan struct{})
	go func() { logger.Attach(st, srv.NotifyLog).Run(sinkCtx); close(sinkDone) }()
	defer func() { stopSink(); <-sinkDone }()
	jm := jobs.NewManager(st, cfg.Workers, srv.NotifyJob)
	srv.Jobs = jm
	srv.Home = &home.Service{Store: st} // feat/widget-home
	jm.Register("demo", jobs.Demo)
	// Feature packages register their job kinds here.
	srv.Review = &review.Queue{Store: st, Notify: srv.NotifyReview}
	srv.Review.Register(review.KindRate, srv.Review.RateKind()) // finished books to rate
	srv.Importer = &importer.Importer{Store: st, Paths: paths, Library: srv.NotifyLibrary, Review: srv.Review}
	srv.Review.Register(importer.KindDuplicate, srv.Importer.DuplicateKind())
	jm.Register(importer.KindImport, srv.Importer.ImportKind())
	jm.Register(importer.KindThumbnails, srv.Importer.ThumbnailsKind())
	srv.Hardcover = hardcover.New(st, hardcover.NewClient(os.Getenv("BOOKSERVER_HARDCOVER_URL")), jm, broker)
	srv.Hardcover.DataDir = paths.Root
	srv.Hardcover.Review = srv.Review
	if err := srv.Importer.RegisterEditions(ctx, jm); err != nil {
		return err
	}
	srv.Importer.RemovalQueued = srv.Hardcover.RemovalQueued
	srv.Importer.EditionChanged = func(id int64) {
		srv.Hardcover.RemovalQueued()
		if _, err := srv.Hardcover.EnqueueApply(ctx, hardcover.ApplyParams{BookIDs: []int64{id}, Force: true}); err != nil {
			slog.Warn("Could not queue edition metadata", "err", err)
		}
	}
	srv.Review.Register(hardcover.ReviewKind, srv.Hardcover.ReviewQueueKind())
	srv.Review.Register(hardcover.GoneKind, srv.Hardcover.GoneQueueKind())
	srv.Review.Register(hardcover.KindConflict, srv.Hardcover.ConflictKind()) // two-way sync conflicts
	if err := srv.Hardcover.LoadToken(ctx); err != nil {
		return err
	}
	srv.Kepub = &kepub.Service{Store: st, Paths: paths, Jobs: jm, Events: broker, Library: srv.NotifyLibrary}
	jm.Register(kepub.KindKepubify, srv.Kepub.Kind())
	srv.Finder = &search.Service{Store: st}
	textIndex, err := content.Open(ctx, paths.ContentDB, false)
	if err != nil {
		return err
	}
	defer textIndex.Close()
	srv.Content = &content.Service{Store: st, Paths: paths, Jobs: jm, Events: broker, Index: textIndex}
	jm.Register(content.KindIndex, srv.Content.Kind())
	// How one-off work is named on the Activity page (GET /jobs/tasks).
	jm.DescribeTask(importer.KindImport, "", jobs.TaskInfo{Title: "Import", Description: "Adds uploaded books to the library."})
	jm.DescribeTask(kepub.KindKepubify, "", jobs.TaskInfo{Title: "KEPUB conversion", Description: "Converts books for the Kobo after they are added or their details change."})
	jm.DescribeTask(content.KindIndex, "", jobs.TaskInfo{Title: "Text index", Description: "Indexes the text inside books for search."})
	jm.DescribeTask(importer.KindThumbnails, "", jobs.TaskInfo{Title: "Thumbnails", Description: "Rebuilds every cover thumbnail."})
	jm.DescribeTask("demo", "", jobs.TaskInfo{Title: "Demo job", Description: "Counts slowly, to test progress."})
	publicURL, err := kobo.ParsePublicURL(cfg.PublicURL)
	if err != nil {
		return err
	}
	srv.Kobo = &kobo.Service{PublicURL: publicURL, Store: st, Paths: paths, Library: srv.NotifyLibrary, Changed: srv.NotifyKobo, ListenAddr: cfg.Addr}
	srv.Kobo.Review = srv.Review
	srv.Review.Register(review.KindReread, srv.Kobo.RereadKind())                                                                            // read books open on a Kobo for longer
	srv.Kobo.ReadingChanged = srv.Hardcover.PushReading                                                                                      // Kobo progress goes on to Hardcover right away
	srv.Highlights = &highlights.Service{Store: st, Paths: paths, Changed: srv.NotifyHighlights, Quotes: hardcover.Quotes{S: srv.Hardcover}} // feat/highlights
	srv.Kobo.Highlights = srv.Highlights
	srv.Reader = &reader.Service{Store: st, Paths: paths, Events: broker, Kobo: srv.Kobo, PlaceChanged: srv.NotifyPlace, Settle: textIndex.Settle} // feat/reader
	srv.Kobo.PlaceChanged = srv.NotifyPlace

	mux := http.NewServeMux()
	mux.Handle("/api/", srv.Handler())
	mux.Handle(kobo.Prefix, srv.Kobo.Handler(kobo.Prefix)) // Kobo eReader sync (api_endpoint)
	mux.Handle("/api/v3/content/", srv.Kobo.RootHandler()) // Kobo highlights, when the Kobo drops the path
	if cfg.UIDir != "-" {
		mux.Handle("/", webui.Handler(cfg.UIDir, cfg.TestServer))
	}

	hs := &http.Server{
		Addr:              cfg.Addr,
		Handler:           withCORS(cfg.CORSOrigins, logRequests(mux)),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	jobsCtx, stopJobs := context.WithCancel(context.Background())
	jobsDone := make(chan struct{})
	go func() { jm.Run(jobsCtx); close(jobsDone) }()
	go srv.Importer.SweepLoop(jobsCtx, 6*time.Hour)
	go srv.Hardcover.Start(jobsCtx)
	go srv.Content.Start(jobsCtx)                                           // text index for searching inside books
	go srv.Highlights.Start(jobsCtx)                                        // Hardcover quotes, trash
	go srv.Reader.Start(jobsCtx)                                            // closes books no longer read
	go srv.Kepub.Start(jobsCtx)                                             // KEPUBs for every book, kept current
	go palette.Worker{Store: st, Events: broker, Paths: paths}.Run(jobsCtx) // cover colours for UIs
	go func() {                                                             // small covers of books that came before there were any
		n, err := covers.FillSmall(jobsCtx, paths)
		if err != nil && jobsCtx.Err() == nil {
			slog.Warn("Could not make every small cover picture", "code", "THM-211", "err", err)
		}
		if n > 0 {
			slog.Info(fmt.Sprintf("Made the small cover pictures of %d book(s).", n), "code", "THM-100")
		}
	}()

	errc := make(chan error, 1)
	go func() {
		slog.Info(fmt.Sprintf("BookServer %s (%s) started: listening on %s, data in %s, %d job workers, log level %s.",
			buildinfo.Release, version, cfg.Addr, dataDir, cfg.Workers, logs.LevelName(logger.Level.Level())), "code", "SYS-001")
		errc <- hs.ListenAndServe()
	}()

	select {
	case err := <-errc:
		stopJobs()
		<-jobsDone
		return err
	case <-ctx.Done():
	}
	slog.Info("Shutting down: finishing requests; running jobs pause and continue after the next start.", "code", "SYS-002")
	beginClose() // end event streams
	stopJobs()   // interrupt jobs; they stay "running" and resume on next start
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = hs.Shutdown(shutCtx)
	<-jobsDone
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	slog.Info("BookServer stopped.", "code", "SYS-003")
	return nil
}

func withCORS(origins []string, next http.Handler) http.Handler {
	if len(origins) == 0 {
		return next
	}
	allowed := map[string]bool{}
	for _, o := range origins {
		allowed[strings.TrimSpace(o)] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" && (allowed["*"] || allowed[o]) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", o)
			h.Set("Vary", "Origin")
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type, Last-Event-ID")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// slowRequest is when a finished request is worth a line at info level.
const slowRequest = 3 * time.Second

// logRequests logs every request at debug level; failed (5xx) and slow ones
// at info/warn level.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The event stream never ends; reading the log would log itself (and
		// a live log page would refetch for its own line, forever).
		if r.URL.Path == "/api/events" || (r.URL.Path == "/api/logs" && r.Method == http.MethodGet) {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		dur := time.Since(start)
		req := r.Method + " " + r.URL.Path
		switch {
		case sw.status >= 500:
			slog.Warn(fmt.Sprintf("Request %s failed with status %d after %s.", req, sw.status, logs.Duration(dur)),
				"code", "HTTP-500", "from", r.RemoteAddr)
		case dur >= slowRequest && !strings.HasPrefix(r.URL.Path, "/api/uploads") && !strings.HasPrefix(r.URL.Path, kobo.Prefix):
			slog.Info(fmt.Sprintf("Request %s was slow: %s (status %d).", req, logs.Duration(dur), sw.status),
				"code", "HTTP-200", "from", r.RemoteAddr)
		default:
			slog.Debug(fmt.Sprintf("%s → %d in %s", req, sw.status, logs.Duration(dur)), "code", "HTTP-100")
		}
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status, w.wrote = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach Flush and deadlines.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return n
	}
	return def
}
