// Package jobs runs slow work in the background so no request ever waits on
// it. Jobs are rows in SQLite (they survive restarts) and are executed by a
// fixed pool of workers inside the server. Every change to a job is passed to
// a Notifier, which turns it into a `job` event on the live stream.
//
// Feature code registers a Handler per job kind:
//
//	m.Register("import", jobs.Kind{Title: "Import", Run: importer.Run})
//
// and starts work with m.Enqueue. Inside Run, call r.Progress often; it is
// cheap (throttled).
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"bookserver/internal/logs"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// Handler does the work. Return a JSON-serialisable result (or nil).
// Return ctx.Err() (or any error wrapping it) when ctx is cancelled.
type Handler func(ctx context.Context, r *Run) (result any, err error)

type Kind struct {
	Title string // default title for jobs of this kind
	Run   Handler
	Quiet bool // per-item jobs: "finished" goes to debug level, failures still warn
	// Variant splits a kind into tasks by its params (see DescribeTask),
	// e.g. "quick" and "full" Hardcover syncs. May be nil.
	Variant func(params json.RawMessage) string
	// Lane: jobs of kinds with the same lane run one at a time, e.g. all
	// Hardcover work, which shares one request allowance; two at once
	// would only split it and keep a worker from other work. "" = none.
	Lane string
	// AfterDone runs once a job of this kind is saved as done, for clean-up
	// that must not happen before that (a stop in between would queue the
	// job again with its inputs gone). If the server stops before it runs,
	// the job stays done and the clean-up is left to the kind's own sweep.
	AfterDone func(params json.RawMessage)
}

// Notifier is told of every change to a job: the whole job, except that
// progress snapshots come without Params (they can be large). It must not
// call the Manager: a new job is told while the Manager holds a lock.
type Notifier func(job dbq.Job)

// runningJob is a claimed job's context and the function that cancels it.
type runningJob struct {
	ctx    context.Context
	cancel context.CancelFunc
}

var ErrUnknownKind = errors.New("unknown job kind")

const (
	eventEvery = 100 * time.Millisecond // max progress events per job
	dbEvery    = time.Second            // max progress writes per job
	keepFor    = 7 * 24 * time.Hour     // finished jobs are pruned after this
)

type Manager struct {
	store   *store.Store
	notify  Notifier
	workers int

	mu      sync.Mutex
	kinds   map[string]Kind
	running map[int64]runningJob // every claimed job, from its claim on
	lanes   map[int64]string     // lane of each running job that has one
	// startMu orders claims and cancels: one claim at a time, so a lane is
	// never taken twice, and a cancel sees a job either still queued or
	// already registered in running, never in between (BS-14). A new job is
	// stored and told as queued under it too, so "running" never comes first.
	startMu sync.Mutex
	wake    chan struct{}
	stopped bool

	// afterClaim, if set, runs in the worker between claim and execute,
	// with the job's context. Tests use it to hold a worker right there.
	afterClaim func(ctx context.Context, j dbq.Job)

	tasks     map[string]describedTask // see DescribeTask
	taskOrder []string
}

func NewManager(s *store.Store, workers int, notify Notifier) *Manager {
	if workers < 1 {
		workers = 1
	}
	if notify == nil {
		notify = func(dbq.Job) {}
	}
	return &Manager{
		store:   s,
		notify:  notify,
		workers: workers,
		kinds:   map[string]Kind{},
		running: map[int64]runningJob{},
		lanes:   map[int64]string{},
		wake:    make(chan struct{}, 1),
	}
}

func (m *Manager) Register(kind string, k Kind) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.kinds[kind] = k
}

// Enqueue stores a new job and wakes a worker. params is marshalled to JSON.
func (m *Manager) Enqueue(ctx context.Context, kind, title string, params any) (dbq.Job, error) {
	m.mu.Lock()
	k, ok := m.kinds[kind]
	m.mu.Unlock()
	if !ok {
		return dbq.Job{}, fmt.Errorf("%w: %q", ErrUnknownKind, kind)
	}
	if title == "" {
		title = k.Title
	}
	p := []byte("{}")
	if params != nil {
		var err error
		if p, err = json.Marshal(params); err != nil {
			return dbq.Job{}, err
		}
	}
	m.startMu.Lock() // no worker takes it before it was told as queued
	j, err := m.store.WQ.CreateJob(ctx, dbq.CreateJobParams{
		Kind: kind, Title: title, Params: string(p), CreatedAt: now(),
	})
	if err == nil {
		m.notify(j)
	}
	m.startMu.Unlock()
	if err != nil {
		return dbq.Job{}, err
	}
	m.poke()
	return j, nil
}

// Cancel stops a running job or drops a queued one. It returns the job as it
// is after the request (a running job turns "canceled" shortly after).
func (m *Manager) Cancel(ctx context.Context, id int64) (dbq.Job, error) {
	m.startMu.Lock()
	m.mu.Lock()
	rj, running := m.running[id]
	m.mu.Unlock()
	if running {
		m.startMu.Unlock()
		rj.cancel()
		// The run stops at its next check; wait a moment for that, so the
		// answer says "canceled" rather than still "running".
		for i := 0; i < 40; i++ {
			j, err := m.store.RQ.GetJob(ctx, id)
			if err != nil || j.Status != "running" || ctx.Err() != nil {
				return j, err
			}
			time.Sleep(50 * time.Millisecond)
		}
		return m.store.RQ.GetJob(ctx, id)
	}
	j, err := m.store.WQ.CancelQueuedJob(ctx, dbq.CancelQueuedJobParams{
		FinishedAt: sql.NullTime{Time: now(), Valid: true}, ID: id,
	})
	m.startMu.Unlock()
	if errors.Is(err, sql.ErrNoRows) {
		return m.store.RQ.GetJob(ctx, id) // already finished, or not found
	}
	if err == nil {
		m.notify(j)
	}
	return j, err
}

// Run starts the workers and blocks until ctx is cancelled. Jobs that were
// running when the server stopped are queued again first. On shutdown,
// running jobs are interrupted and left "running", so the next start picks
// them up again.
func (m *Manager) Run(ctx context.Context) {
	if n, err := m.store.WQ.RequeueRunningJobs(ctx); err != nil {
		slog.Error("Could not queue the jobs that were interrupted by the last stop again", "code", "JOB-901", "err", err)
	} else if n > 0 {
		slog.Info(fmt.Sprintf("Continuing %d job(s) that were interrupted when the server last stopped.", n), "code", "JOB-001")
	}

	var wg sync.WaitGroup
	for i := 0; i < m.workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.worker(ctx)
		}()
	}
	go m.pruneLoop(ctx)
	m.poke()
	<-ctx.Done()
	m.mu.Lock()
	m.stopped = true
	m.mu.Unlock()
	wg.Wait()
}

func (m *Manager) poke() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) worker(ctx context.Context) {
	for {
		j, err := m.claim(ctx)
		switch {
		case err == nil:
			m.poke() // there may be more; let another idle worker look
			if m.afterClaim != nil {
				m.mu.Lock()
				jctx := m.running[j.ID].ctx
				m.mu.Unlock()
				m.afterClaim(jctx, j)
			}
			m.execute(ctx, j)
			continue
		case errors.Is(err, sql.ErrNoRows):
		case ctx.Err() != nil:
			return
		default:
			slog.Error("Could not pick up the next job", "code", "JOB-902", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
		case <-time.After(30 * time.Second):
		}
	}
}

// claim takes the oldest queued job that may start now: kinds whose lane
// has a running job wait. The job's cancel function is registered before
// anyone can cancel it, so a cancel right after the claim is not lost.
func (m *Manager) claim(ctx context.Context) (dbq.Job, error) {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	m.mu.Lock()
	busy := map[string]bool{}
	for _, l := range m.lanes {
		busy[l] = true
	}
	var blocked []string
	for name, k := range m.kinds {
		if k.Lane != "" && busy[k.Lane] {
			blocked = append(blocked, name)
		}
	}
	m.mu.Unlock()
	at := sql.NullTime{Time: now(), Valid: true}
	var j dbq.Job
	var err error
	if len(blocked) == 0 {
		j, err = m.store.WQ.ClaimNextJob(ctx, at)
	} else {
		j, err = m.store.WQ.ClaimNextJobExcept(ctx, dbq.ClaimNextJobExceptParams{StartedAt: at, Blocked: blocked})
	}
	if err == nil {
		jctx, cancel := context.WithCancel(ctx)
		m.mu.Lock()
		m.running[j.ID] = runningJob{ctx: jctx, cancel: cancel}
		if l := m.kinds[j.Kind].Lane; l != "" {
			m.lanes[j.ID] = l
		}
		m.mu.Unlock()
	}
	return j, err
}

// execute runs a job that claim took. parent is the worker's context.
func (m *Manager) execute(parent context.Context, j dbq.Job) {
	m.mu.Lock()
	k, ok := m.kinds[j.Kind]
	rj, claimed := m.running[j.ID]
	if !claimed {
		rj.ctx, rj.cancel = context.WithCancel(parent)
		m.running[j.ID] = rj
	}
	ctx, cancel := rj.ctx, rj.cancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.running, j.ID)
		_, laned := m.lanes[j.ID]
		delete(m.lanes, j.ID)
		m.mu.Unlock()
		cancel()
		if laned {
			m.poke() // the next job of that lane may start
		}
	}()

	m.notify(j)
	r := &Run{m: m, job: j, Params: json.RawMessage(j.Params)}
	ctx = logs.WithJob(ctx, j.ID)
	started := time.Now()
	slog.Debug(fmt.Sprintf("Started job %q.", j.Title), "code", "JOB-101", "job", j.ID, "kind", j.Kind)

	var result any
	var err error
	switch {
	case ctx.Err() != nil:
		err = ctx.Err() // canceled between claim and start: don't begin
	case !ok:
		err = fmt.Errorf("%w: %q", ErrUnknownKind, j.Kind)
	default:
		result, err = safeRun(ctx, k.Run, r)
	}

	if parent.Err() != nil && (err != nil || !ok) {
		return // interrupted by shutting down: stays "running", requeued on next start
	}
	// A job that finished its work is saved as done even while the server
	// stops, so it is never run again.

	status := "done"
	var errText sql.NullString
	switch {
	case err != nil && ctx.Err() != nil:
		status = "canceled"
		slog.Info(fmt.Sprintf("Job %q was canceled after %s.", j.Title, logs.Duration(time.Since(started))),
			"code", "JOB-120", "job", j.ID, "kind", j.Kind)
	case err != nil:
		status = "failed"
		errText = sql.NullString{String: err.Error(), Valid: true}
		slog.Warn(fmt.Sprintf("Job %q failed after %s", j.Title, logs.Duration(time.Since(started))),
			"code", "JOB-210", "job", j.ID, "kind", j.Kind, "err", err)
	default:
		msg := fmt.Sprintf("Finished job %q in %s.", j.Title, logs.Duration(time.Since(started)))
		if last := r.lastMessage(); last != "" {
			msg = strings.TrimSuffix(msg, ".") + ": " + last
		}
		// Per-book jobs (one KEPUB, one cover) only at debug level, or the
		// log fills up with them; their package logs what matters.
		lvl := slog.LevelInfo
		if k.Quiet {
			lvl = slog.LevelDebug
		}
		slog.Log(context.Background(), lvl, msg, "code", "JOB-110", "job", j.ID, "kind", j.Kind)
	}
	var res sql.NullString
	if result != nil {
		if b, merr := json.Marshal(result); merr == nil {
			res = sql.NullString{String: string(b), Valid: true}
		}
	}
	r.mu.Lock()
	progress, message := r.job.Progress, r.job.Message
	r.mu.Unlock()
	if status == "done" {
		progress = 1
	}
	fin, ferr := m.store.WQ.FinishJob(context.Background(), dbq.FinishJobParams{
		Status: status, Result: res, Error: errText, Progress: progress, Message: message,
		FinishedAt: sql.NullTime{Time: now(), Valid: true}, ID: j.ID,
	})
	if ferr != nil {
		slog.Error(fmt.Sprintf("Could not save the result of job %q", j.Title), "code", "JOB-903", "job", j.ID, "err", ferr)
		return
	}
	m.notify(fin)
	if status == "done" && ok && k.AfterDone != nil {
		k.AfterDone(json.RawMessage(j.Params))
	}
}

func safeRun(ctx context.Context, h Handler, r *Run) (res any, err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error(fmt.Sprintf("Job %q crashed (a bug in the server): %v", r.job.Title, p),
				"code", "JOB-900", "job", r.job.ID, "kind", r.job.Kind, "stack", string(debug.Stack()))
			err = fmt.Errorf("internal error: %v", p)
		}
	}()
	return h(ctx, r)
}

func (m *Manager) pruneLoop(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if _, err := m.store.WQ.PruneFinishedJobs(ctx, sql.NullTime{Time: now().Add(-keepFor), Valid: true}); err != nil && ctx.Err() == nil {
			slog.Error("Could not delete old finished jobs", "code", "JOB-904", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Run is the handle a Handler gets for its job.
type Run struct {
	Params json.RawMessage

	m         *Manager
	mu        sync.Mutex
	job       dbq.Job
	lastEvent time.Time
	lastDB    time.Time
}

func (r *Run) ID() int64 { return r.job.ID }

func (r *Run) lastMessage() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.job.Message
}

// Decode unmarshals the job's params into v.
func (r *Run) Decode(v any) error { return json.Unmarshal(r.Params, v) }

// Progress reports how far the job is (0..1) and what it is doing. Calls are
// throttled, so it is fine to call it for every item.
func (r *Run) Progress(fraction float64, message string) {
	fraction = min(max(fraction, 0), 1)
	r.mu.Lock()
	r.job.Progress, r.job.Message = fraction, message
	t := time.Now()
	sendEvent := t.Sub(r.lastEvent) >= eventEvery
	writeDB := t.Sub(r.lastDB) >= dbEvery
	if sendEvent {
		r.lastEvent = t
	}
	if writeDB {
		r.lastDB = t
	}
	snapshot := r.job
	r.mu.Unlock()

	if sendEvent {
		// Progress events leave the params out: an index job's params hold
		// every book id, and these events go out up to ten times a second
		// and stay in the replay buffer (PERF-04). GET /jobs/{id} has them.
		ev := snapshot
		ev.Params = ""
		r.m.notify(ev)
	}
	if writeDB {
		_ = r.m.store.WQ.UpdateJobProgress(context.Background(), dbq.UpdateJobProgressParams{
			Progress: fraction, Message: message, ID: snapshot.ID,
		})
	}
}

func now() time.Time { return time.Now().UTC() }
