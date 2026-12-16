// Command bookserver is the BookServer server: API, background jobs and the
// default web UI in one binary.
package main

import (
	"bookserver/internal/home"
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"bookserver/internal/api"
	"bookserver/internal/config"
	"bookserver/internal/events"
	"bookserver/internal/hardcover"
	"bookserver/internal/importer"
	"bookserver/internal/jobs"
	"bookserver/internal/kepub"
	"bookserver/internal/kobo"
	"bookserver/internal/palette"
	"bookserver/internal/review"
	"bookserver/internal/store"
	"bookserver/internal/webui"
)

var version = "dev" // set with -ldflags "-X main.version=..."

func main() {
	cfg := config.Config{}
	flag.StringVar(&cfg.Addr, "addr", env("BOOKSERVER_ADDR", ":8200"), "listen address")
	flag.StringVar(&cfg.DataDir, "data", env("BOOKSERVER_DATA", "./data"), "data directory (database, books, covers)")
	flag.StringVar(&cfg.UIDir, "ui-dir", env("BOOKSERVER_UI_DIR", ""), `serve the UI from this folder instead of the built-in one ("-" = API only)`)
	cors := flag.String("cors", env("BOOKSERVER_CORS", ""), `comma separated origins allowed to use the API from another host ("*" = any)`)
	flag.IntVar(&cfg.Workers, "workers", envInt("BOOKSERVER_WORKERS", 2), "background job workers")
	debug := flag.Bool("debug", os.Getenv("BOOKSERVER_DEBUG") != "", "debug logging")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		println(version)
		return
	}
	if *cors != "" {
		cfg.CORSOrigins = strings.Split(*cors, ",")
	}
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	if err := run(cfg); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(cfg config.Config) error {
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

	closing, beginClose := context.WithCancel(context.Background())
	defer beginClose()
	broker := events.NewBroker()
	srv := &api.Server{Store: st, Events: broker, Paths: paths, Version: version, StartedAt: time.Now().UTC(), Closing: closing}
	jm := jobs.NewManager(st, cfg.Workers, srv.NotifyJob)
	srv.Jobs = jm
	srv.Home = &home.Service{Store: st} // feat/widget-home
	jm.Register("demo", jobs.Demo)
	// Feature packages register their job kinds here.
	srv.Review = &review.Queue{Store: st, Notify: srv.NotifyReview}
	srv.Importer = &importer.Importer{Store: st, Paths: paths, Library: srv.NotifyLibrary, Review: srv.Review}
	srv.Review.Register(importer.KindDuplicate, srv.Importer.DuplicateKind())
	jm.Register(importer.KindImport, srv.Importer.ImportKind())
	jm.Register(importer.KindThumbnails, srv.Importer.ThumbnailsKind())
	srv.Hardcover = hardcover.New(st, hardcover.NewClient(os.Getenv("BOOKSERVER_HARDCOVER_URL")), jm, broker)
	srv.Hardcover.DataDir = paths.Root
	srv.Hardcover.Review = srv.Review
	srv.Review.Register(hardcover.ReviewKind, srv.Hardcover.ReviewQueueKind())
	srv.Review.Register(hardcover.KindConflict, srv.Hardcover.ConflictKind()) // two-way sync conflicts
	if err := srv.Hardcover.LoadToken(ctx); err != nil {
		return err
	}
	srv.Kepub = &kepub.Service{Store: st, Paths: paths, Jobs: jm, Events: broker, Library: srv.NotifyLibrary}
	jm.Register(kepub.KindKepubify, srv.Kepub.Kind())
	srv.Kobo = &kobo.Service{Store: st, Paths: paths, Library: srv.NotifyLibrary, Changed: srv.NotifyKobo, ListenAddr: cfg.Addr}
	srv.Kobo.ReadingChanged = srv.Hardcover.PushReading // Kobo progress goes on to Hardcover right away

	mux := http.NewServeMux()
	mux.Handle("/api/", srv.Handler())
	mux.Handle(kobo.Prefix, srv.Kobo.Handler(kobo.Prefix)) // Kobo eReader sync (api_endpoint)
	if cfg.UIDir != "-" {
		mux.Handle("/", webui.Handler(cfg.UIDir))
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
	go srv.Kepub.Start(jobsCtx)                                             // KEPUBs for every book, kept current
	go palette.Worker{Store: st, Events: broker, Paths: paths}.Run(jobsCtx) // cover colours for UIs

	errc := make(chan error, 1)
	go func() {
		slog.Info("bookserver listening", "addr", cfg.Addr, "data", dataDir, "version", version)
		errc <- hs.ListenAndServe()
	}()

	select {
	case err := <-errc:
		stopJobs()
		<-jobsDone
		return err
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	beginClose() // end event streams
	stopJobs()   // interrupt jobs; they stay "running" and resume on next start
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = hs.Shutdown(shutCtx)
	<-jobsDone
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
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

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if r.URL.Path != "/api/events" {
			slog.Debug("http", "method", r.Method, "path", r.URL.Path, "dur", time.Since(start))
		}
	})
}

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
