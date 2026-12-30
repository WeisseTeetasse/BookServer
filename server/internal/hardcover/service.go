package hardcover

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"bookserver/internal/events"
	"bookserver/internal/isbnscan"
	"bookserver/internal/jobs"
	"bookserver/internal/review"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// Job kinds.
const (
	KindRefresh = "hardcover.refresh"
	KindMatch   = "hardcover.match"
)

// Settings keys (server-owned, in the settings table).
const (
	keyToken = "hardcover.token"
	keyUser  = "hardcover.user"
	keyState = "hardcover.state"
	// keyJournal is the id of the last reading journal event seen.
	keyJournal = "hardcover.journal"
)

const (
	defaultRefreshEvery = 30 * time.Minute // quick sync: lists + changed statuses, ~3 requests
	fullRefreshEvery    = 6 * time.Hour    // full sync: also catches deletions
	bookDetailsTTL      = 30 * 24 * time.Hour
	searchTTL           = 24 * time.Hour
)

// matchDebounce is how long newly added books are collected before one
// match job starts for all of them (a variable for tests).
var matchDebounce = 10 * time.Second

// Service is the Hardcover feature: what internal/api calls and what the
// job workers run.
type Service struct {
	Store  *store.Store
	Client *Client
	Jobs   *jobs.Manager
	Events *events.Broker

	// DataDir is the data folder; book_files.path is relative to it. When
	// set, matching also reads the ISBNs printed inside the EPUB.
	DataDir string

	// Review is the shared review queue; uncertain and missing matches wait
	// there as ReviewKind items. Optional (tests).
	Review *review.Queue

	// RefreshEvery is how often lists and statuses are refreshed in the
	// background (default 30 min; every 6 h the refresh is a full one).
	// Zero keeps the default.
	RefreshEvery time.Duration

	stateMu   sync.Mutex
	enqueueMu sync.Mutex // check-then-enqueue of one-at-a-time jobs

	// accountMu orders token changes against local records of remote
	// changes (commitFor): held exclusively only while the token is
	// swapped, shared only around a local write. Never across a request.
	accountMu sync.RWMutex

	applyMu      sync.Mutex
	applyPending []int64
	applyTimer   *time.Timer
	syncMu       sync.Mutex    // one comparison run at a time
	wakeCh       chan struct{} // nudges the sync loop
	quotaSeen    chan struct{} // the allowance to be saved (quota.go)
	upNextRetry  time.Time     // leaveUpNext waits until then after a failure (under syncMu)
	upNextFails  int
	listWritten  sync.Map // list id -> when a book was added or taken off here (saveLists)

	editMu sync.Mutex // edits by hand against jobs reading a book's details (edits.go)

	shelfMu    sync.Mutex // shelfBooks' cache (duplicates.go)
	shelfStamp int64
	shelfCache *shelfGen
}

// New wires the service and registers its job kinds.
func New(st *store.Store, client *Client, jm *jobs.Manager, broker *events.Broker) *Service {
	s := &Service{Store: st, Client: client, Jobs: jm, Events: broker, wakeCh: make(chan struct{}, 1), quotaSeen: make(chan struct{}, 1)}
	client.OnQuota = func() {
		select {
		case s.quotaSeen <- struct{}{}:
		default: // already asked
		}
	}
	// Hardcover work shares one request allowance: one job at a time.
	// Applying details makes one request per 100 books (covers come from the
	// image host), so it runs beside the others, but not beside itself.
	const lane = "hardcover"
	jm.Register(KindRefresh, jobs.Kind{Title: "Hardcover sync", Run: s.runRefresh, Variant: refreshVariant, Lane: lane})
	jm.Register(KindSync, jobs.Kind{Title: "Sync with Hardcover", Run: s.runSync, Lane: lane})
	jm.Register(KindMatch, jobs.Kind{Title: "Match books on Hardcover", Run: s.runMatch, Lane: lane})
	jm.Register(KindApply, jobs.Kind{Title: "Apply Hardcover details", Run: s.runApply, Lane: "hardcover.apply"})
	jm.Register(KindCover, jobs.Kind{Title: "Change a book's cover", Run: s.runCover, Lane: "hardcover.apply"})
	jm.Register(KindRecheck, jobs.Kind{Title: "Check a Hardcover duplicate again", Run: s.runRecheck, Lane: lane})
	jm.DescribeTask(KindRefresh, "quick", jobs.TaskInfo{
		Title:       "Hardcover quick sync",
		Description: "Fetches your Hardcover lists and the reading statuses that changed since the last sync.",
		Every:       "every 30 minutes",
		Next:        func(ctx context.Context) (time.Time, string) { return s.nextRefresh(ctx, false) },
	})
	jm.DescribeTask(KindRefresh, "full", jobs.TaskInfo{
		Title:       "Hardcover full sync",
		Description: "Fetches every list and reading status again, which also catches books removed on Hardcover.",
		Every:       "every 6 hours",
		Next:        func(ctx context.Context) (time.Time, string) { return s.nextRefresh(ctx, true) },
	})
	jm.DescribeTask(KindSync, "", jobs.TaskInfo{Title: "Sync with Hardcover", Description: "Compares every linked book with Hardcover and sends what changed (Sync now)."})
	jm.DescribeTask(KindMatch, "", jobs.TaskInfo{Title: "Match books on Hardcover", Description: "Looks up new library books on Hardcover and links the confident matches."})
	jm.DescribeTask(KindRecheck, "", jobs.TaskInfo{Title: "Check a Hardcover duplicate again", Description: "Fetches your Hardcover shelves and matches one book again (Check again on a duplicate)."})
	jm.DescribeTask(KindCover, "", jobs.TaskInfo{Title: "Change a book's cover", Description: "Shows the cover you picked for a book."})
	jm.DescribeTask(KindApply, "", jobs.TaskInfo{Title: "Apply Hardcover details", Description: "Copies title, authors, series and cover from Hardcover onto linked books."})
	return s
}

// refreshVariant splits refresh jobs into the quick and the full sync task.
func refreshVariant(params json.RawMessage) string {
	var p RefreshParams
	if json.Unmarshal(params, &p) == nil && p.Full {
		return "full"
	}
	return "quick"
}

// nextRefresh is when the regular quick or full refresh runs next, or why
// it does not run.
func (s *Service) nextRefresh(ctx context.Context, full bool) (time.Time, string) {
	if !s.Client.HasToken() {
		return time.Time{}, "No Hardcover token is set."
	}
	st := s.state(ctx)
	if st.TokenRejected {
		return time.Time{}, "Hardcover rejected the token."
	}
	last, every := st.LastRefreshAt, s.refreshEvery()
	if full {
		last, every = st.LastFullRefreshAt, fullRefreshEvery
		if !s.cacheReady(ctx) {
			last = nil // the sync waits for a full fetch with this token
		}
	}
	// A time still to come was noted while the clock was ahead: it says nothing.
	at := time.Now()
	next := at
	if last != nil && !last.After(at) {
		next = maxTime(last.Add(every), next)
	}
	// After a failure neither is tried again before the next regular one.
	if failed := st.RefreshFailedAt; failed != nil && !failed.After(at) {
		next = maxTime(failed.Add(s.refreshEvery()), next)
	}
	return next, ""
}

func (s *Service) refreshEvery() time.Duration {
	if s.RefreshEvery <= 0 {
		return defaultRefreshEvery
	}
	return s.RefreshEvery
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// ---- events ----

// Event is the payload of `hardcover` events: something in the Hardcover
// cache changed; refetch what is shown of that part.
type Event struct {
	What    string  `json:"what"` // status | lists | userBooks | matches | sync | journal | upNext
	ListIDs []int64 `json:"listIds,omitempty"`
	BookIDs []int64 `json:"bookIds,omitempty"` // library book ids (matches, sync, upNext); none = any book
}

func (s *Service) publish(e Event) {
	if s.Events != nil {
		s.Events.Publish("hardcover", e)
	}
}

// libraryEvent mirrors api.LibraryEvent (same JSON) without importing api.
type libraryEvent struct {
	Action  string  `json:"action"`
	BookIDs []int64 `json:"bookIds"`
}

func (s *Service) publishLibrary(ids []int64) {
	if s.Events != nil && len(ids) > 0 {
		s.Events.Publish("library", libraryEvent{Action: "updated", BookIDs: ids})
	}
}

// ---- settings and status ----

type syncState struct {
	LastRefreshAt     *time.Time `json:"lastRefreshAt,omitempty"`
	LastFullRefreshAt *time.Time `json:"lastFullRefreshAt,omitempty"`
	// RefreshFailedAt is when the last refresh failed; nil once one worked.
	RefreshFailedAt *time.Time `json:"refreshFailedAt,omitempty"`
	// UserBooksSince is when the last status fetch started; the next quick
	// sync asks only for statuses changed after it.
	UserBooksSince *time.Time `json:"userBooksSince,omitempty"`
	LastError      string     `json:"lastError,omitempty"`
	LastErrorAt    *time.Time `json:"lastErrorAt,omitempty"`
	TokenRejected  bool       `json:"tokenRejected,omitempty"`
	// CacheToken is the fingerprint of the token whose account's shelf the
	// cache holds from a full fetch (account.go). The sync runs only while
	// it matches the stored token.
	CacheToken string `json:"cacheToken,omitempty"`
}

func (s *Service) setting(ctx context.Context, key string) (string, error) {
	row, err := s.Store.RQ.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return row.Value, err
}

func (s *Service) putSetting(ctx context.Context, key, value string) error {
	return s.Store.WQ.UpsertSetting(ctx, dbq.UpsertSettingParams{Key: key, Value: value, UpdatedAt: now()})
}

func (s *Service) state(ctx context.Context) syncState {
	var st syncState
	if v, _ := s.setting(ctx, keyState); v != "" {
		_ = json.Unmarshal([]byte(v), &st)
	}
	return st
}

func (s *Service) updateState(ctx context.Context, fn func(*syncState)) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	st := s.state(ctx)
	fn(&st)
	b, _ := json.Marshal(st)
	if err := s.putSetting(ctx, keyState, string(b)); err != nil {
		slog.Error("Could not save the Hardcover connection state", "code", "HC-901", "err", err)
	}
	s.publish(Event{What: "status"})
}

// LoadToken reads the stored token into the client. Call once at startup.
func (s *Service) LoadToken(ctx context.Context) error {
	t, err := s.setting(ctx, keyToken)
	if err != nil {
		return err
	}
	s.Client.SetToken(t)
	s.loadQuota(ctx)
	return nil
}

// Status is the connection state shown in settings.
type Status struct {
	Configured    bool
	TokenHint     string // last 4 characters, to recognise the token
	TokenRejected bool
	User          *User
	LastRefreshAt *time.Time
	LastError     string
	LastErrorAt   *time.Time
	Quota         Quota
	Lists         int
	UserBooks     int
	Matches       map[string]int
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	tok, err := s.setting(ctx, keyToken)
	if err != nil {
		return Status{}, err
	}
	st := s.state(ctx)
	out := Status{
		Configured: tok != "", TokenRejected: st.TokenRejected,
		LastRefreshAt: st.LastRefreshAt, LastError: st.LastError, LastErrorAt: st.LastErrorAt,
		Quota: s.Client.Quota(), Matches: map[string]int{},
	}
	if len(tok) >= 4 {
		out.TokenHint = tok[len(tok)-4:]
	}
	if v, _ := s.setting(ctx, keyUser); v != "" {
		var u User
		if json.Unmarshal([]byte(v), &u) == nil && u.ID != 0 {
			out.User = &u
		}
	}
	err = s.Store.R.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM hc_lists), (SELECT COUNT(*) FROM hc_user_books)`).
		Scan(&out.Lists, &out.UserBooks)
	if err != nil {
		return Status{}, err
	}
	counts, err := s.Store.RQ.CountHCMatchesByState(ctx)
	if err != nil {
		return Status{}, err
	}
	for _, c := range counts {
		out.Matches[c.State] = int(c.N)
	}
	return out, nil
}

// SetToken stores a new token and starts a sync, which also checks it.
func (s *Service) SetToken(ctx context.Context, token string) (dbq.Job, error) {
	token = NormalizeToken(token)
	if token == "" {
		return dbq.Job{}, errors.New("token is empty")
	}
	changed := tokenFingerprint(token) != s.Client.TokenFingerprint()
	if err := s.swapToken(func() error {
		if err := s.putSetting(ctx, keyToken, token); err != nil {
			return err
		}
		s.Client.SetToken(token)
		return nil
	}); err != nil {
		return dbq.Job{}, err
	}
	if changed {
		s.cancelAccountJobs(ctx)
	}
	s.updateState(ctx, func(st *syncState) {
		st.TokenRejected, st.LastError, st.LastErrorAt, st.RefreshFailedAt = false, "", nil, nil
	})
	return s.enqueueRefresh(ctx, true, true)
}

// ClearToken forgets the token. The cache stays until another account's
// token is set (then it is replaced).
func (s *Service) ClearToken(ctx context.Context) error {
	if err := s.swapToken(func() error {
		if err := s.Store.WQ.DeleteSetting(ctx, keyToken); err != nil {
			return err
		}
		s.Client.SetToken("")
		return nil
	}); err != nil {
		return err
	}
	s.cancelAccountJobs(ctx)
	s.updateState(ctx, func(st *syncState) { st.TokenRejected = false })
	return nil
}

// accountJobKinds work on one account's shelf: a token change makes them
// pointless. Matching and applying book details are about Hardcover's
// books, not an account, and go on.
var accountJobKinds = []string{KindRefresh, KindSync, KindRecheck}

// cancelAccountJobs drops queued and stops running jobs of the account the
// token pointed at before (a queued fetch stays: it has not begun, and
// fetches with the new token) (a running one would stop at its next book
// anyway). Nothing waiting to be sent is lost: what was not sent stays
// in the library and in hc_sync_queue, and the new account's first full
// refresh compares every linked book again (account.go). A running job is
// stopped in the background, so changing the token never waits for it.
func (s *Service) cancelAccountJobs(ctx context.Context) {
	rows, err := s.Store.RQ.ListJobsByStatus(ctx, dbq.ListJobsByStatusParams{Statuses: []string{"queued", "running"}, Limit: 200})
	if err != nil {
		return
	}
	for _, j := range rows {
		if !slices.Contains(accountJobKinds, j.Kind) {
			continue
		}
		if j.Kind == KindRefresh && j.Status == "queued" {
			continue // not begun: it takes the new token when it starts (and serves it)
		}
		if j.Status == "running" {
			go s.Jobs.Cancel(context.WithoutCancel(ctx), j.ID)
			continue
		}
		_, _ = s.Jobs.Cancel(ctx, j.ID)
	}
}

// ---- jobs: enqueueing ----

// activeJob returns a queued or running job of this kind, if any.
func (s *Service) activeJob(ctx context.Context, kind string, match func(json.RawMessage) bool) (dbq.Job, bool) {
	rows, err := s.Store.RQ.ListJobsByStatus(ctx, dbq.ListJobsByStatusParams{Statuses: []string{"queued", "running"}, Limit: 200})
	if err != nil {
		return dbq.Job{}, false
	}
	for _, j := range rows {
		if j.Kind == kind && (match == nil || match(json.RawMessage(j.Params))) {
			return j, true
		}
	}
	return dbq.Job{}, false
}

// RefreshParams are a refresh job's params.
type RefreshParams struct {
	// Full refetches every list and status (catching deletions) instead of
	// only what changed.
	Full bool `json:"full,omitempty"`
}

// EnqueueRefresh starts a sync of lists, statuses and ratings, or returns
// the one already queued or running that covers it (a full one covers a
// quick one), so pressing Fetch twice never runs two at once.
func (s *Service) EnqueueRefresh(ctx context.Context, full bool) (dbq.Job, error) {
	return s.enqueueRefresh(ctx, full, false)
}

// enqueueRefresh with afterRunning queues a new run even while one is
// running (a new token must be checked with a run that uses it); a queued
// one is still reused.
func (s *Service) enqueueRefresh(ctx context.Context, full, afterRunning bool) (dbq.Job, error) {
	if !s.Client.HasToken() {
		return dbq.Job{}, ErrNoToken
	}
	s.enqueueMu.Lock()
	defer s.enqueueMu.Unlock()
	rows, err := s.Store.RQ.ListJobsByStatus(ctx, dbq.ListJobsByStatusParams{Statuses: []string{"queued", "running"}, Limit: 200})
	if err != nil {
		return dbq.Job{}, err
	}
	for _, j := range rows {
		var p RefreshParams
		if j.Kind != KindRefresh || json.Unmarshal([]byte(j.Params), &p) != nil || (full && !p.Full) {
			continue
		}
		if j.Status == "queued" || !afterRunning {
			return j, nil
		}
	}
	return s.Jobs.Enqueue(ctx, KindRefresh, "", RefreshParams{Full: full})
}

// MatchParams selects the books a match job looks at.
type MatchParams struct {
	BookIDs []int64 `json:"bookIds,omitempty"` // these books (confirmed/rejected ones are kept unless Force)
	All     bool    `json:"all,omitempty"`     // every library book never matched
	Force   bool    `json:"force,omitempty"`   // redo confirmed/rejected matches of BookIDs too
}

// EnqueueMatch starts matching library books against Hardcover.
func (s *Service) EnqueueMatch(ctx context.Context, p MatchParams) (dbq.Job, error) {
	if !s.Client.HasToken() {
		return dbq.Job{}, ErrNoToken
	}
	if len(p.BookIDs) == 0 && !p.All {
		return dbq.Job{}, errors.New("give bookIds or all")
	}
	if p.All {
		if j, ok := s.activeJob(ctx, KindMatch, func(raw json.RawMessage) bool {
			var q MatchParams
			return json.Unmarshal(raw, &q) == nil && q.All
		}); ok && j.Status == "queued" {
			return j, nil
		}
	}
	title := "Match books on Hardcover"
	if n := len(p.BookIDs); n == 1 {
		title = "Match a book on Hardcover"
	} else if n > 1 {
		title = fmt.Sprintf("Match %d books on Hardcover", n)
	}
	return s.Jobs.Enqueue(ctx, KindMatch, title, p)
}

// ---- background loop ----

// Start runs the background parts: the periodic refresh and matching of
// newly added library books. It returns when ctx ends.
func (s *Service) Start(ctx context.Context) {
	every := s.refreshEvery()
	go s.watchLibrary(ctx)
	go s.syncLoop(ctx)
	go s.saveQuotaLoop(ctx)

	check := func() {
		due := func(full bool) bool {
			next, why := s.nextRefresh(ctx, full)
			return why == "" && !next.After(time.Now())
		}
		if full := due(true); full || due(false) {
			if _, err := s.EnqueueRefresh(ctx, full); err != nil && ctx.Err() == nil {
				slog.Warn("Could not schedule the regular Hardcover refresh", "code", "HC-902", "err", err)
			}
		}
	}
	// Linked books whose Hardcover details were never applied, and
	// unlinked ones still showing them.
	if ids, err := s.Store.RQ.BooksNeedingMetadata(ctx); err == nil && len(ids) > 0 {
		if _, err := s.EnqueueApply(ctx, ApplyParams{All: true}); err != nil && ctx.Err() == nil {
			slog.Warn("Could not queue Hardcover details for linked books", "code", "HC-903", "err", err)
		}
	}
	// Books imported while the server was down or the token was missing
	// (also checked after every refresh: matchNeverMatched).
	if s.Client.HasToken() {
		s.matchNeverMatched(ctx)
	}
	check()
	// Checked every minute (reading one setting), so the next run shown in
	// the app is right to the minute.
	t := time.NewTicker(min(every/3, time.Minute))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			check()
		}
	}
}

// watchLibrary matches books shortly after they are added, batching
// imports that add many books at once.
func (s *Service) watchLibrary(ctx context.Context) {
	if s.Events == nil {
		return
	}
	var pending []int64
	var timer <-chan time.Time
	for ctx.Err() == nil {
		_, _, ch, cancel := s.Events.Subscribe(0)
	loop:
		for {
			select {
			case <-ctx.Done():
				cancel()
				return
			case ev, ok := <-ch:
				if !ok {
					break loop // dropped for being slow; subscribe again
				}
				if ev.Name != "library" {
					continue
				}
				var le libraryEvent
				if json.Unmarshal(ev.Data, &le) != nil || le.Action != "added" {
					continue
				}
				pending = append(pending, le.BookIDs...)
				if timer == nil {
					timer = time.After(matchDebounce)
				}
			case <-timer:
				timer = nil
				ids := pending
				pending = nil
				if s.Client.HasToken() && len(ids) > 0 {
					if _, err := s.EnqueueMatch(ctx, MatchParams{BookIDs: ids}); err != nil {
						slog.Warn("Could not queue new books for matching on Hardcover", "code", "HC-904", "err", err)
					}
				}
			}
		}
		cancel()
	}
}

// ---- refresh job ----

func (s *Service) failState(ctx context.Context, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	t := now()
	if errors.Is(err, ErrUnauthorized) {
		slog.Error("Hardcover refused the API token, so syncing has stopped. Enter a new token under Settings, Hardcover sync", "code", "HC-910", "err", err)
	} else {
		slog.Warn("Talking to Hardcover failed; it is tried again at the next refresh", "code", "HC-230", "err", err)
	}
	s.updateState(ctx, func(st *syncState) {
		st.LastError, st.LastErrorAt = err.Error(), &t
		if errors.Is(err, ErrUnauthorized) {
			st.TokenRejected = true
		}
	})
}

func (s *Service) runRefresh(ctx context.Context, r *jobs.Run) (any, error) {
	var p RefreshParams
	if err := r.Decode(&p); err != nil {
		return nil, err
	}
	res, err := s.refresh(ctx, p.Full, r.Progress)
	if err != nil {
		s.failState(ctx, err)
		if !errors.Is(err, context.Canceled) {
			t := now()
			s.updateState(ctx, func(st *syncState) { st.RefreshFailedAt = &t })
		}
		return nil, err
	}
	s.matchNeverMatched(ctx)
	return res, nil
}

// matchNeverMatched queues a match job for library books that were never
// looked up on Hardcover: imported while no token was set or the token was
// refused, or skipped by a failed lookup (BS-32). It runs after every
// successful refresh, so it costs one query when there is nothing to do.
func (s *Service) matchNeverMatched(ctx context.Context) {
	if _, busy := s.activeJob(ctx, KindMatch, nil); busy {
		return // a running match covers them, or picks them up next time
	}
	ids, err := s.Store.RQ.BookIDsWithoutMatch(ctx)
	if err != nil || len(ids) == 0 {
		return
	}
	if _, err := s.EnqueueMatch(ctx, MatchParams{All: true}); err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "Could not queue never-matched books for matching on Hardcover", "code", "HC-907", "err", err)
	}
}

type refreshResult struct {
	Full      bool   `json:"full"`
	User      string `json:"user"`
	Lists     int    `json:"lists"`
	UserBooks int    `json:"userBooks"`
	Books     int    `json:"booksFetched"`
}

// refresh syncs the cache. A quick refresh (the 30-minute one) costs about
// three requests when nothing changed: it refetches only lists whose count
// or update time changed and only statuses changed since the last sync. A
// full one also checks the account and picks up deletions.
func (s *Service) refresh(ctx context.Context, full bool, progress func(float64, string)) (refreshResult, error) {
	// One account from start to end: a token changed meanwhile gets its own
	// refresh (SetToken queues one), and this one marks the cache as the
	// pinned token's (account.go).
	ctx, fp := s.Client.Pin(ctx)
	st := s.state(ctx)
	var me User
	if v, _ := s.setting(ctx, keyUser); v != "" {
		_ = json.Unmarshal([]byte(v), &me)
	}
	if me.ID == 0 || st.UserBooksSince == nil || st.CacheToken != fp {
		// A new token may belong to another account: check it and fetch
		// its whole shelf before anything is compared (account.go).
		full = true
	}
	res := refreshResult{Full: full}
	if full {
		progress(0.02, "Checking the Hardcover account")
		var err error
		if me, err = s.Client.Me(ctx); err != nil {
			return res, err
		}
		if err := s.switchUser(ctx, me); err != nil {
			return res, err
		}
	}
	res.User = me.Username

	progress(0.08, "Fetching lists")
	asked := now()
	lists, err := s.Client.MyLists(ctx)
	if err != nil {
		return res, err
	}
	followedOK := true
	if followed, err := s.Client.FollowedLists(ctx, me.ID); err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		// The cached followed lists stay as they are (BS-31).
		followedOK = false
		slog.WarnContext(ctx, "Could not load the Hardcover lists you follow; your own lists still sync and the followed ones keep their last state", "code", "HC-220", "err", err)
	} else {
		lists = append(lists, followed...)
	}
	entries := make(map[int64][]ListEntry, len(lists))
	for i, l := range lists {
		progress(0.1+0.3*float64(i)/float64(max(len(lists), 1)), "Fetching list “"+l.Name+"”")
		if l.BooksCount == 0 {
			entries[l.ID] = nil
			continue
		}
		if !full && listUnchanged(ctx, s.Store.RQ, l) {
			continue // keep the cached books
		}
		e, err := s.Client.ListBooks(ctx, l.ID)
		if err != nil {
			return res, err
		}
		entries[l.ID] = e
	}
	if err := s.saveLists(ctx, lists, entries, followedOK, asked); err != nil {
		return res, err
	}
	res.Lists = len(lists)
	ids := make([]int64, 0, len(lists))
	for _, l := range lists {
		ids = append(ids, l.ID)
	}
	if !followedOK {
		_ = s.Store.R.QueryRowContext(ctx, `SELECT count(*) FROM hc_lists`).Scan(&res.Lists)
	}
	s.publish(Event{What: "lists", ListIDs: ids})

	progress(0.4, "Fetching reading statuses and ratings")
	started := now()
	var since *time.Time
	if !full {
		t := st.UserBooksSince.Add(-2 * time.Minute) // overlap against clock skew
		since = &t
	}
	ubs, err := s.Client.UserBooks(ctx, me.ID, since, func(n int) {
		progress(0.45, fmt.Sprintf("Fetched %d reading statuses", n))
	})
	if err != nil {
		return res, err
	}
	if err := s.saveUserBooks(ctx, ubs, started, full); err != nil {
		return res, err
	}
	if full {
		// The cache now holds this token's account in full: the sync may
		// compare against it.
		s.updateState(ctx, func(st *syncState) { st.CacheToken = fp })
	}
	changedHC := make([]int64, 0, len(ubs))
	for _, u := range ubs {
		changedHC = append(changedHC, u.BookID)
	}
	res.UserBooks = len(ubs)
	if full || len(ubs) > 0 {
		s.publish(Event{What: "userBooks"})
	}

	if full {
		if err := s.checkLinks(ctx); err != nil {
			if ctx.Err() != nil || isAccountError(err) {
				return res, err
			}
			slog.WarnContext(ctx, "Could not check whether the linked books are still on Hardcover", "code", "HC-280", "err", err)
		}
	}
	n, err := s.fetchMissingBooks(ctx, func(done int) {
		progress(0.6+0.35*min(float64(done)/500, 1), fmt.Sprintf("Fetched details for %d books", done))
	})
	res.Books = n
	if err != nil {
		return res, err
	}
	if n > 0 {
		s.publish(Event{What: "lists", ListIDs: ids})
		s.publish(Event{What: "userBooks"})
	}
	if full {
		s.refreshAppliedDetails(ctx)
	}
	// Two-way sync: compare the books whose Hardcover entry changed.
	progress(0.97, "Comparing with the library")
	s.syncAfterRefresh(ctx, full, changedHC)
	// Reading history and goals for the home widgets (feat/widget-home).
	if err := s.refreshJournalAndGoals(ctx, me.ID); err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		slog.WarnContext(ctx, "Could not load your reading journal and goals from Hardcover", "code", "HC-270", "err", err)
	}

	t := now()
	s.updateState(ctx, func(st *syncState) {
		st.LastRefreshAt, st.LastError, st.LastErrorAt, st.TokenRejected = &t, "", nil, false
		st.RefreshFailedAt = nil
		st.UserBooksSince = &started
		if full {
			st.LastFullRefreshAt = &t
		}
	})
	if full {
		progress(1, fmt.Sprintf("%d lists, %d statuses", res.Lists, res.UserBooks))
	} else {
		progress(1, fmt.Sprintf("%d lists, %d changed statuses", res.Lists, res.UserBooks))
	}
	return res, nil
}

// switchUser records the account. When it is another account than the one
// recorded, everything of the old account is dropped first (account.go), so
// the sync starts over against the new account's shelf.
func (s *Service) switchUser(ctx context.Context, me User) error {
	var old User
	if v, _ := s.setting(ctx, keyUser); v != "" {
		_ = json.Unmarshal([]byte(v), &old)
	}
	if old.ID == me.ID && old.Username == me.Username {
		return nil
	}
	if old.ID != 0 && old.ID != me.ID {
		// No comparison may run on the old account's data meanwhile. The
		// callers (refresh, account) never hold syncMu here.
		s.syncMu.Lock()
		var resolved []int64
		err := s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
			var err error
			resolved, err = s.resetAccountTx(ctx, tx)
			if err != nil {
				return err
			}
			b, _ := json.Marshal(me)
			_, err = tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
				ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, keyUser, string(b), now())
			return err
		})
		if err == nil {
			s.updateState(ctx, func(st *syncState) {
				st.CacheToken, st.UserBooksSince, st.LastFullRefreshAt = "", nil, nil
			})
		}
		s.syncMu.Unlock()
		if err != nil {
			return err
		}
		if s.Review != nil {
			s.Review.Resolved(resolved...)
		}
		slog.InfoContext(ctx, "The Hardcover account changed; the old account's shelf, lists and sync history were dropped and every linked book is compared again",
			"code", "HC-140", "from", old.Username, "to", me.Username)
		s.publish(Event{What: "lists"})
		s.publish(Event{What: "userBooks"})
		s.publish(Event{What: "sync"})
		s.publish(Event{What: "status"})
		return nil
	}
	b, _ := json.Marshal(me)
	if err := s.putSetting(ctx, keyUser, string(b)); err != nil {
		return err
	}
	s.publish(Event{What: "status"})
	return nil
}

// saveLists stores the fetched lists. Lists no longer there are deleted, but
// only among the kinds that were fetched: with followedFetched false (the
// followed lists could not be loaded) the cached followed lists stay. A list
// changed from here since the refresh asked is newer than the answer and stays
// as it is until the next refresh.
func (s *Service) saveLists(ctx context.Context, lists []List, entries map[int64][]ListEntry, followedFetched bool, asked time.Time) error {
	t := now()
	return s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		keep := make([]int64, 0, len(lists))
		for i, l := range lists {
			keep = append(keep, l.ID)
			if at, ok := s.listWritten.Load(l.ID); ok && !at.(time.Time).Before(asked) {
				continue
			}
			if err := q.UpsertHCList(ctx, dbq.UpsertHCListParams{
				ID: l.ID, Name: l.Name, Slug: nullStr(l.Slug), Description: nullStr(l.Description),
				BooksCount: int64(l.BooksCount), Ranked: boolInt(l.Ranked), Own: boolInt(l.Own),
				Position: int64(i), RemoteUpdatedAt: nullTime(l.UpdatedAt), FetchedAt: t,
			}); err != nil {
				return err
			}
			es, refetched := entries[l.ID]
			if !refetched {
				continue
			}
			if err := q.DeleteHCListBooks(ctx, l.ID); err != nil {
				return err
			}
			for _, e := range es {
				if err := q.InsertHCListBook(ctx, dbq.InsertHCListBookParams{ListID: l.ID, HcBookID: e.BookID, Position: int64(e.Position)}); err != nil {
					return err
				}
			}
		}
		if !followedFetched {
			query, args := `DELETE FROM hc_lists WHERE own = 1`, []any{}
			if len(keep) > 0 {
				query += ` AND id NOT IN (` + strings.TrimSuffix(strings.Repeat("?,", len(keep)), ",") + `)`
				for _, id := range keep {
					args = append(args, id)
				}
			}
			_, err := tx.ExecContext(ctx, query, args...)
			return err
		}
		if len(keep) == 0 {
			return q.DeleteAllHCLists(ctx)
		}
		return q.DeleteHCListsNotIn(ctx, keep)
	})
}

// saveUserBooks stores statuses. After a full fetch, rows not seen again
// were removed on Hardcover and are deleted.
//
// The answer is Hardcover's shelf as it was when the refresh asked (started).
// An entry cached since then, by a push that finished meanwhile, is newer and
// is kept: the old answer would look like a change made on Hardcover and the
// comparison would take it back into the library (BS-07). The answer still
// wins when Hardcover's own timestamp says it is newer (an edit made there
// after the push).
func (s *Service) saveUserBooks(ctx context.Context, ubs []UserBook, started time.Time, full bool) error {
	return s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		since, err := cachedSince(ctx, tx, started)
		if err != nil {
			return err
		}
		t := now()
		for _, u := range ubs {
			if at, ok := since[u.BookID]; ok && (u.UpdatedAt == nil || !at.Valid || !u.UpdatedAt.After(at.Time)) {
				continue
			}
			if err := q.UpsertHCUserBook(ctx, userBookParams(u, t)); err != nil {
				return err
			}
		}
		if !full {
			return nil
		}
		return q.DeleteHCUserBooksFetchedBefore(ctx, started)
	})
}

// cachedSince gives the entries cached at or after t, with Hardcover's
// timestamp for each: the rows the deletion above spares.
func cachedSince(ctx context.Context, tx *sql.Tx, t time.Time) (map[int64]sql.NullTime, error) {
	rows, err := tx.QueryContext(ctx, `SELECT hc_book_id, remote_updated_at FROM hc_user_books WHERE fetched_at >= ?`, t)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]sql.NullTime{}
	for rows.Next() {
		var id int64
		var at sql.NullTime
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

func userBookParams(u UserBook, t time.Time) dbq.UpsertHCUserBookParams {
	p := dbq.UpsertHCUserBookParams{
		HcBookID: u.BookID, UserBookID: u.ID, Status: u.Status,
		Rating: nullFloat(u.Rating), Progress: nullFloat(u.Progress),
		StartedAt: nullTime(u.StartedAt), FinishedAt: nullTime(u.FinishedAt),
		DateAdded: nullTime(u.DateAdded), RemoteUpdatedAt: nullTime(u.UpdatedAt), FetchedAt: t,
		ReadID:         sql.NullInt64{Int64: u.ReadID, Valid: u.ReadID != 0},
		Review:         sql.NullString{String: u.Review, Valid: u.Review != ""},
		ReviewedAt:     nullTime(u.ReviewedAt),
		ReviewSpoilers: boolInt(u.ReviewSpoiler),
		Audio:          boolInt(u.Audio),
	}
	if u.ProgressPages != nil {
		p.ProgressPages = sql.NullInt64{Int64: int64(*u.ProgressPages), Valid: true}
	}
	if u.EditionPages != nil {
		p.EditionPages = sql.NullInt64{Int64: int64(*u.EditionPages), Valid: true}
	}
	return p
}

// listUnchanged reports whether the cached copy of a list is current.
func listUnchanged(ctx context.Context, q *dbq.Queries, l List) bool {
	c, err := q.GetHCList(ctx, l.ID)
	if err != nil || c.BooksCount != int64(l.BooksCount) || !c.RemoteUpdatedAt.Valid || l.UpdatedAt == nil {
		return false
	}
	return c.RemoteUpdatedAt.Time.Equal(l.UpdatedAt.UTC())
}

// fetchMissingBooks loads details for books we know only by id (or whose
// details are old), 100 per request.
func (s *Service) fetchMissingBooks(ctx context.Context, progress func(int)) (int, error) {
	done := 0
	for round := 0; round < 200; round++ {
		ids, err := s.Store.RQ.HCBookIDsMissingDetails(ctx, dbq.HCBookIDsMissingDetailsParams{
			StaleBefore: now().Add(-bookDetailsTTL), Lim: 100,
		})
		if err != nil || len(ids) == 0 {
			return done, err
		}
		books, err := s.Client.Books(ctx, Background, ids)
		if err != nil {
			return done, err
		}
		found := map[int64]bool{}
		for _, b := range books {
			found[b.ID] = b.Complete
		}
		if err := s.saveBooks(ctx, books); err != nil {
			return done, err
		}
		// Ids Hardcover does not know get a placeholder so we stop asking; a
		// merged record keeps what it has, and counts as asked too.
		for _, id := range ids {
			if !found[id] {
				if err := s.Store.WQ.AddHCPlaceholder(ctx, dbq.AddHCPlaceholderParams{ID: id, Title: placeholderTitle(id), FetchedAt: now()}); err != nil {
					return done, err
				}
			}
		}
		done += len(ids)
		progress(done)
	}
	return done, nil
}

// placeholderTitle stands in for the title of a book we know only by id.
func placeholderTitle(id int64) string { return fmt.Sprintf("Hardcover book %d", id) }

func (s *Service) saveBooks(ctx context.Context, books []Book) error {
	if len(books) == 0 {
		return nil
	}
	return s.Store.InTx(ctx, func(q *dbq.Queries, _ *sql.Tx) error {
		t := now()
		for _, b := range books {
			p := hcBookParams(b, t)
			if err := q.UpsertHCBook(ctx, p); err != nil {
				return err
			}
			if b.Complete {
				if err := q.SetHCBookRemovable(ctx, dbq.SetHCBookRemovableParams{
					Subtitle: p.Subtitle, Description: p.Description, Pages: p.Pages,
					SeriesName: p.SeriesName, SeriesPosition: p.SeriesPosition,
					Genres: jsonList(b.Genres), Moods: jsonList(b.Moods), ID: b.ID,
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// jsonList stores a list that was asked for: an empty one is "[]", not NULL.
func jsonList(in []string) sql.NullString {
	b, _ := json.Marshal(nonNil(in))
	return sql.NullString{String: string(b), Valid: true}
}

func hcBookParams(b Book, t time.Time) dbq.UpsertHCBookParams {
	authors, _ := json.Marshal(nonNil(b.Authors))
	isbns, _ := json.Marshal(nonNil(b.ISBNs))
	p := dbq.UpsertHCBookParams{
		ID: b.ID, Title: b.Title, Subtitle: nullStr(b.Subtitle), Slug: nullStr(b.Slug),
		Authors: string(authors), SeriesName: nullStr(b.SeriesName), SeriesPosition: nullFloat(b.SeriesPosition),
		ImageUrl: nullStr(b.ImageURL), Description: nullStr(b.Description), Rating: nullFloat(b.Rating),
		Isbns: string(isbns), FetchedAt: t,
	}
	if b.ReleaseYear > 0 {
		p.ReleaseYear = sql.NullInt64{Int64: int64(b.ReleaseYear), Valid: true}
	}
	if b.Pages > 0 {
		p.Pages = sql.NullInt64{Int64: int64(b.Pages), Valid: true}
	}
	if b.UsersCount > 0 {
		p.UsersCount = sql.NullInt64{Int64: int64(b.UsersCount), Valid: true}
	}
	return p
}

// ---- match job ----

type matchResult struct {
	Matched int `json:"matched"`
	Review  int `json:"review"`
	None    int `json:"none"`
	Skipped int `json:"skipped"`
}

func (s *Service) runMatch(ctx context.Context, r *jobs.Run) (any, error) {
	var p MatchParams
	if err := r.Decode(&p); err != nil {
		return nil, err
	}
	ids := p.BookIDs
	if p.All {
		var err error
		if ids, err = s.Store.RQ.BookIDsWithoutMatch(ctx); err != nil {
			return nil, err
		}
	}
	var res matchResult
	var changedBooks, changedMatches, apply []int64
	defer func() { s.enqueueApplyQuietly(context.WithoutCancel(ctx), apply) }()
	flush := func() {
		s.publishLibrary(changedBooks)
		if len(changedMatches) > 0 {
			s.publish(Event{What: "matches", BookIDs: changedMatches})
		}
		changedBooks, changedMatches = nil, nil
	}
	defer flush()
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		msg := fmt.Sprintf("%d of %d", i+1, len(ids))
		var title string
		if s.Store.R.QueryRowContext(ctx, `SELECT title FROM books WHERE id = ?`, id).Scan(&title) == nil {
			msg += ": " + title
		}
		r.Progress(float64(i)/float64(max(len(ids), 1)), msg)
		d, linked, err := s.matchOne(ctx, id, p.Force)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) { // book deleted meanwhile
				res.Skipped++
				continue
			}
			if ctx.Err() != nil || errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrDailyQuota) || errors.Is(err, ErrNoToken) {
				s.failState(ctx, err)
				return res, err
			}
			slog.WarnContext(ctx, "Could not look up a book on Hardcover; it is skipped this time", "code", "HC-210", "book", id, "err", err)
			res.Skipped++
			continue
		}
		switch d {
		case DecideAuto:
			res.Matched++
			if linked {
				slog.InfoContext(ctx, fmt.Sprintf("Linked book %d to Hardcover (confident match).", id), "code", "HC-110", "book", id)
			}
		case DecideReview:
			res.Review++
			slog.DebugContext(ctx, fmt.Sprintf("Book %d has only uncertain Hardcover matches; they wait on the review page.", id), "code", "HC-120", "book", id)
		case DecideNone:
			res.None++
			slog.InfoContext(ctx, fmt.Sprintf("Found no match on Hardcover for book %d.", id), "code", "HC-130", "book", id)
		default:
			res.Skipped++
			continue
		}
		changedMatches = append(changedMatches, id)
		if d == DecideAuto {
			apply = append(apply, id) // skipped there when already applied
		}
		if linked {
			changedBooks = append(changedBooks, id)
		}
		if len(changedMatches) >= 20 {
			flush()
		}
	}
	r.Progress(1, fmt.Sprintf("%d matched, %d to review, %d not found", res.Matched, res.Review, res.None))
	return res, nil
}

// localBook loads what matching needs about a library book.
func (s *Service) localBook(ctx context.Context, id int64) (LocalBook, dbq.BookForMatchingRow, error) {
	row, err := s.Store.RQ.BookForMatching(ctx, id)
	if err != nil {
		return LocalBook{}, row, err
	}
	lb := LocalBook{ID: id, Title: row.Title, Subtitle: row.Subtitle.String, ISBN: row.Isbn.String}
	if len(row.PublishedDate.String) >= 4 {
		fmt.Sscanf(row.PublishedDate.String[:4], "%d", &lb.Year)
	}
	authors, err := s.Store.RQ.AuthorsForBooks(ctx, []int64{id})
	if err != nil {
		return lb, row, err
	}
	for _, a := range authors {
		lb.Authors = append(lb.Authors, a.Name)
	}
	lb.Printed = s.printedISBNs(ctx, id)
	return lb, row, nil
}

// printedISBNs reads the ISBNs printed in the book's EPUB (copyright page
// and back matter). Errors only mean there is nothing to add.
func (s *Service) printedISBNs(ctx context.Context, bookID int64) []string {
	if s.DataDir == "" {
		return nil
	}
	files, err := s.Store.RQ.BookFilePaths(ctx, bookID)
	if err != nil {
		return nil
	}
	for _, f := range files {
		if f.Format != "epub" && f.Format != "kepub" {
			continue
		}
		isbns, err := isbnscan.Scan(filepath.Join(s.DataDir, filepath.FromSlash(f.Path)))
		if err != nil {
			slog.DebugContext(ctx, "Could not read a printed ISBN from the book file", "code", "HC-101", "book", bookID, "err", err)
			continue
		}
		return isbns
	}
	return nil
}

// foundISBN gives a book without an ISBN the one printed inside. It is the
// file's own detail: kept with the others in book_metadata, so it is still
// there when details are applied again, and shown unless the owner set the
// ISBN by hand.
func (s *Service) foundISBN(ctx context.Context, id int64, isbn string) error {
	return s.Store.InTx(ctx, func(q *dbq.Queries, _ *sql.Tx) error {
		meta, err := q.GetBookMetadata(ctx, id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			if changed, err := setFileISBN(&meta, isbn, false); err != nil {
				return err
			} else if changed {
				if err := q.SetBookFileValues(ctx, dbq.SetBookFileValuesParams{FileValues: meta.FileValues, BookID: id}); err != nil {
					return err
				}
			}
		}
		e, err := loadEdits(ctx, q, id)
		if err != nil || e.ISBN != nil {
			return err
		}
		return q.SetBookISBNIfEmpty(ctx, dbq.SetBookISBNIfEmptyParams{Isbn: nullStr(isbn), UpdatedAt: now(), ID: id})
	})
}

// matchOne finds and scores candidates for one library book, stores them,
// and links the book when the match is confident. Returns "" when the book
// was skipped (user decision kept).
func (s *Service) matchOne(ctx context.Context, id int64, force bool) (Decision, bool, error) {
	// What the match looked like before the lookup: a manual decision made
	// while Hardcover is asked (seconds, or minutes when rate limited) wins
	// over this automatic one (BS-33).
	before, err := s.Store.RQ.GetHCMatch(ctx, id)
	hadMatch := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	manual := func(m dbq.HcMatch) bool { return m.State == "confirmed" || m.State == "rejected" }
	if !force && hadMatch && manual(before) {
		return "", false, nil
	}
	lb, row, err := s.localBook(ctx, id)
	if err != nil {
		return "", false, err
	}
	ranked, method, err := s.findCandidates(ctx, lb)
	if err != nil {
		return "", false, err
	}
	d := Decide(ranked)

	// A book without an ISBN in its metadata gets the one printed inside,
	// preferring the one that led to the match.
	if !row.Isbn.Valid || row.Isbn.String == "" {
		if isbn := chooseISBN(lb, ranked); isbn != "" {
			if err := s.foundISBN(ctx, id, isbn); err != nil {
				return "", false, err
			}
			defer s.publishLibrary([]int64{id})
		}
	}

	// Keep the best five, with their details cached for the review screen.
	if len(ranked) > 5 {
		ranked = ranked[:5]
	}
	books := make([]Book, len(ranked))
	for i, c := range ranked {
		books[i] = c.Book
	}
	if err := s.saveBooks(ctx, books); err != nil {
		return "", false, err
	}
	cands, _ := json.Marshal(nonNil(ranked))
	m := dbq.UpsertHCMatchParams{BookID: id, State: string(d), Method: method, Candidates: string(cands), UpdatedAt: now()}
	if len(ranked) > 0 {
		m.HcBookID = sql.NullInt64{Int64: ranked[0].BookID, Valid: true}
		m.Score = ranked[0].Score
	}
	linked, decidedMeanwhile := false, false
	var added, removed []int64
	err = s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		cur, err := q.GetHCMatch(ctx, id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && manual(cur) && (!hadMatch || !cur.UpdatedAt.Equal(before.UpdatedAt)) {
			decidedMeanwhile = true
			return nil
		}
		// The link may have been set or removed by hand meanwhile too.
		var curLink sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT hardcover_id FROM books WHERE id = ?`, id).Scan(&curLink); err != nil {
			return err
		}
		if curLink != row.HardcoverID {
			decidedMeanwhile = true
			return nil
		}
		if err := q.UpsertHCMatch(ctx, m); err != nil {
			return err
		}
		// Uncertain and missing matches wait in the review queue.
		if d == DecideAuto {
			if removed, err = removeQuestions(ctx, q, id); err != nil {
				return err
			}
		} else {
			reason := ReasonUncertain
			if d == DecideNone {
				reason = ReasonNotFound
			}
			item, err := review.AddTx(ctx, q, review.Item{Kind: ReviewKind, BookID: id, Reason: reason})
			if err != nil {
				return err
			}
			added = []int64{item.ID}
		}
		if d == DecideAuto && (!row.HardcoverID.Valid || row.HardcoverID.Int64 != ranked[0].BookID) {
			linked = true
			if err := q.SetBookHardcoverID(ctx, dbq.SetBookHardcoverIDParams{
				HardcoverID: sql.NullInt64{Int64: ranked[0].BookID, Valid: true}, UpdatedAt: now(), ID: id,
			}); err != nil {
				return err
			}
			added, err = store.LinkedEditions(ctx, tx, id)
			return err
		}
		return nil
	})
	if err == nil && decidedMeanwhile {
		slog.DebugContext(ctx, fmt.Sprintf("Book %d was matched by hand while Hardcover was asked; the automatic match is dropped.", id), "code", "HC-121", "book", id)
		return "", false, nil
	}
	if err == nil && s.Review != nil {
		s.Review.Added(added...)
		s.Review.Resolved(removed...)
	}
	return d, linked, err
}

// findCandidates looks a book up by ISBN first, then by search; a second,
// title-only search runs when the first finds nothing convincing.
func (s *Service) findCandidates(ctx context.Context, lb LocalBook) ([]Candidate, string, error) {
	var pool []Book
	byISBN := map[int64][]string{}
	method := "search"

	var forms []string
	for _, isbn := range lb.ISBNs() {
		forms = append(forms, ISBNForms(isbn)...)
	}
	if len(forms) > 0 {
		ids, matched, err := s.Client.BooksByISBN(ctx, Background, forms)
		if err != nil {
			return nil, "", err
		}
		if len(ids) > 0 {
			books, err := s.Client.Books(ctx, Background, ids[:min(len(ids), 10)])
			if err != nil {
				return nil, "", err
			}
			byISBN = matched
			pool = append(pool, books...)
			if ranked := Rank(lb, pool, byISBN); Decide(ranked) == DecideAuto {
				return ranked, "isbn", nil
			}
			method = "isbn+search"
		}
	}

	title := strings.TrimSpace(lb.Title)
	if title == "" {
		return Rank(lb, pool, byISBN), method, nil
	}
	// Hardcover's search ranks title-only queries best; adding the author
	// helps with common titles. Stop as soon as there is an exact match.
	queries := []string{title}
	if len(lb.Authors) > 0 {
		queries = append(queries, title+" "+authorKeyString(lb.Authors[0]))
	}
	for _, q := range queries {
		hits, err := s.Client.SearchBooks(ctx, Background, q, 1, 10)
		if err != nil {
			return nil, "", err
		}
		pool = append(pool, hits...)
		ranked := Rank(lb, pool, byISBN)
		if len(ranked) > 0 && ranked[0].Score >= 0.95 && Decide(ranked) == DecideAuto {
			break
		}
	}
	return Rank(lb, pool, byISBN), method, nil
}

// chooseISBN picks the printed ISBN to store on a book: one found on the
// matched Hardcover book's editions if possible, else the best printed one.
func chooseISBN(lb LocalBook, ranked []Candidate) string {
	if len(lb.Printed) == 0 {
		return ""
	}
	if len(ranked) > 0 {
		for _, x := range ranked[0].Book.ISBNs {
			if n := NormalizeISBN(x); n != "" && contains(lb.Printed, n) {
				return n
			}
		}
	}
	return lb.Printed[0]
}

// authorKeyString turns "Le Guin, Ursula K." into "Ursula K. Le Guin" for
// search queries.
func authorKeyString(name string) string {
	if i := strings.IndexByte(name, ','); i > 0 {
		if rest := strings.TrimSpace(name[i+1:]); rest != "" && !isSuffix(rest) {
			return rest + " " + strings.TrimSpace(name[:i])
		}
	}
	return name
}

// ---- reads for the API ----

// BookView is a cached Hardcover book plus the library books linked to it.
type BookView struct {
	Book
	LibraryBookIDs []int64
}

func bookFromRow(r dbq.HcBook) Book {
	b := Book{
		ID: r.ID, Title: r.Title, Subtitle: r.Subtitle.String, Slug: r.Slug.String,
		SeriesName: r.SeriesName.String, ImageURL: r.ImageUrl.String, Description: r.Description.String,
		ReleaseYear: int(r.ReleaseYear.Int64), Pages: int(r.Pages.Int64), UsersCount: int(r.UsersCount.Int64),
	}
	_ = json.Unmarshal([]byte(r.Authors), &b.Authors)
	_ = json.Unmarshal([]byte(r.Isbns), &b.ISBNs)
	if r.SeriesPosition.Valid {
		v := r.SeriesPosition.Float64
		b.SeriesPosition = &v
	}
	if r.Rating.Valid {
		v := r.Rating.Float64
		b.Rating = &v
	}
	return b
}

// views adds library links to books.
func (s *Service) views(ctx context.Context, books []Book) ([]BookView, error) {
	ids := make([]sql.NullInt64, len(books))
	for i, b := range books {
		ids[i] = sql.NullInt64{Int64: b.ID, Valid: true}
	}
	links := map[int64][]int64{}
	if len(ids) > 0 {
		rows, err := s.Store.RQ.LibraryBooksForHCIDs(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			links[r.HardcoverID.Int64] = append(links[r.HardcoverID.Int64], r.ID)
		}
	}
	out := make([]BookView, len(books))
	for i, b := range books {
		out[i] = BookView{Book: b, LibraryBookIDs: links[b.ID]}
	}
	return out, nil
}

// Book returns a cached Hardcover book.
func (s *Service) Book(ctx context.Context, id int64) (BookView, error) {
	r, err := s.Store.RQ.GetHCBook(ctx, id)
	if err != nil {
		return BookView{}, err
	}
	v, err := s.views(ctx, []Book{bookFromRow(r)})
	if err != nil {
		return BookView{}, err
	}
	return v[0], nil
}

// Lists returns the cached lists.
func (s *Service) Lists(ctx context.Context) ([]List, error) {
	rows, err := s.Store.RQ.ListHCLists(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]List, len(rows))
	for i, r := range rows {
		out[i] = listFromRow(r)
	}
	return out, nil
}

func listFromRow(r dbq.HcList) List {
	l := List{
		ID: r.ID, Name: r.Name, Slug: r.Slug.String, Description: r.Description.String,
		BooksCount: int(r.BooksCount), Ranked: r.Ranked != 0, Own: r.Own != 0,
	}
	if r.RemoteUpdatedAt.Valid {
		t := r.RemoteUpdatedAt.Time
		l.UpdatedAt = &t
	}
	return l
}

// ListEntryView is one book on a list.
type ListEntryView struct {
	Position int
	Book     BookView
}

// List returns one cached list with its books in list order.
func (s *Service) List(ctx context.Context, id int64) (List, []ListEntryView, error) {
	r, err := s.Store.RQ.GetHCList(ctx, id)
	if err != nil {
		return List{}, nil, err
	}
	rows, err := s.Store.RQ.HCListBooks(ctx, id)
	if err != nil {
		return List{}, nil, err
	}
	books := make([]Book, len(rows))
	for i, row := range rows {
		books[i] = bookFromRow(dbq.HcBook{
			ID: row.ID, Title: row.Title, Subtitle: row.Subtitle, Slug: row.Slug, Authors: row.Authors,
			SeriesName: row.SeriesName, SeriesPosition: row.SeriesPosition, ReleaseYear: row.ReleaseYear,
			Pages: row.Pages, ImageUrl: row.ImageUrl, Description: row.Description, Rating: row.Rating,
			UsersCount: row.UsersCount, Isbns: row.Isbns, FetchedAt: row.FetchedAt,
		})
	}
	views, err := s.views(ctx, books)
	if err != nil {
		return List{}, nil, err
	}
	out := make([]ListEntryView, len(rows))
	for i := range rows {
		out[i] = ListEntryView{Position: int(rows[i].Position), Book: views[i]}
	}
	return listFromRow(r), out, nil
}

// UserBookView is the user's Hardcover status for a book.
type UserBookView struct {
	UserBook
	Book BookView
}

// UserBooks returns the cached statuses, optionally of one status only.
func (s *Service) UserBooks(ctx context.Context, status string) ([]UserBookView, error) {
	rows, err := s.Store.RQ.ListHCUserBooks(ctx)
	if err != nil {
		return nil, err
	}
	var out []UserBookView
	var books []Book
	for _, r := range rows {
		if status != "" && r.Status != status {
			continue
		}
		ub := UserBook{
			ID: r.UserBookID, BookID: r.HcBookID, Status: r.Status,
			Rating: floatP(r.Rating), Progress: floatP(r.Progress),
			StartedAt: timeP(r.StartedAt), FinishedAt: timeP(r.FinishedAt),
			DateAdded: timeP(r.DateAdded), UpdatedAt: timeP(r.RemoteUpdatedAt),
		}
		if r.ProgressPages.Valid {
			n := int(r.ProgressPages.Int64)
			ub.ProgressPages = &n
		}
		b := Book{ID: r.HcBookID, Title: r.Title.String, Slug: r.Slug.String, ImageURL: r.ImageUrl.String}
		if r.Authors.Valid {
			_ = json.Unmarshal([]byte(r.Authors.String), &b.Authors)
		}
		out = append(out, UserBookView{UserBook: ub})
		books = append(books, b)
	}
	// Prefer the full cached details where we have them.
	ids := make([]int64, len(books))
	for i, b := range books {
		ids[i] = b.ID
	}
	if full, err := s.cachedBooks(ctx, ids); err == nil {
		byID := make(map[int64]Book, len(full))
		for _, b := range full {
			byID[b.ID] = b
		}
		for i, b := range books {
			if f, ok := byID[b.ID]; ok {
				books[i] = f
			}
		}
	}
	views, err := s.views(ctx, books)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Book = views[i]
	}
	return out, nil
}

// Search searches Hardcover (or looks up an ISBN). Results are cached for a
// day, so repeating a search costs nothing.
func (s *Service) Search(ctx context.Context, q string, page int) ([]BookView, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	page = max(page, 1)
	key := fmt.Sprintf("%s|%d", fold(q), page)
	if c, err := s.Store.RQ.GetHCSearch(ctx, key); err == nil && time.Since(c.FetchedAt) < searchTTL {
		var ids []int64
		if json.Unmarshal([]byte(c.HcBookIds), &ids) == nil {
			if books, err := s.cachedBooks(ctx, ids); err == nil && len(books) == len(ids) {
				return s.views(ctx, books)
			}
		}
	}
	if !s.Client.HasToken() {
		return nil, ErrNoToken
	}
	var books []Book
	var err error
	if slug := hardcoverSlug(q); slug != "" {
		// A link copied from hardcover.app: that book, whatever the page.
		var ids []int64
		if ids, err = s.Client.BookIDsBySlug(ctx, Interactive, slug); err == nil && len(ids) > 0 && page == 1 {
			books, err = s.Client.Books(ctx, Interactive, ids)
		}
	} else if forms := ISBNForms(q); len(forms) > 0 && page == 1 {
		var ids []int64
		if ids, err = s.Client.BookIDsByISBN(ctx, Interactive, forms); err == nil && len(ids) > 0 {
			books, err = s.Client.Books(ctx, Interactive, ids[:min(len(ids), 25)])
		}
	} else {
		books, err = s.Client.SearchBooks(ctx, Interactive, q, page, 20)
	}
	if err != nil {
		return nil, err
	}
	if err := s.saveBooks(ctx, books); err != nil {
		return nil, err
	}
	ids := make([]int64, len(books))
	for i, b := range books {
		ids[i] = b.ID
	}
	raw, _ := json.Marshal(ids)
	_ = s.Store.WQ.PutHCSearch(ctx, dbq.PutHCSearchParams{Key: key, HcBookIds: string(raw), FetchedAt: now()})
	_ = s.Store.WQ.PruneHCSearch(ctx, now().Add(-searchTTL))
	return s.views(ctx, books)
}

func (s *Service) cachedBooks(ctx context.Context, ids []int64) ([]Book, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.Store.RQ.HCBooksByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]Book, len(rows))
	for _, r := range rows {
		byID[r.ID] = bookFromRow(r)
	}
	out := make([]Book, 0, len(ids))
	for _, id := range ids {
		if b, ok := byID[id]; ok {
			out = append(out, b)
		}
	}
	return out, nil
}

// ---- matches ----

// MatchView is the matching state of one library book.
type MatchView struct {
	BookID     int64
	State      string
	HCBookID   *int64
	Score      float64
	Method     string
	Candidates []CandidateView
	UpdatedAt  time.Time
	// Linked is the Hardcover book the library book is linked to now, as
	// it stands on the user's account (Match only; nil when not linked).
	Linked *LinkedShelf
}

type CandidateView struct {
	Book    BookView
	Score   float64
	Reasons []string
	ByISBN  bool
	// ISBNSource is "printed", "metadata" or "".
	ISBNSource string
}

func (s *Service) matchView(ctx context.Context, m dbq.HcMatch) (MatchView, error) {
	v := MatchView{BookID: m.BookID, State: m.State, Score: m.Score, Method: m.Method, UpdatedAt: m.UpdatedAt}
	if m.HcBookID.Valid {
		id := m.HcBookID.Int64
		v.HCBookID = &id
	}
	var cands []Candidate
	_ = json.Unmarshal([]byte(m.Candidates), &cands)
	ids := make([]int64, len(cands))
	for i, c := range cands {
		ids[i] = c.BookID
	}
	books, err := s.cachedBooks(ctx, ids)
	if err != nil {
		return v, err
	}
	views, err := s.views(ctx, books)
	if err != nil {
		return v, err
	}
	byID := map[int64]BookView{}
	for _, bv := range views {
		byID[bv.ID] = bv
	}
	for _, c := range cands {
		bv, ok := byID[c.BookID]
		if !ok {
			continue
		}
		v.Candidates = append(v.Candidates, CandidateView{Book: bv, Score: c.Score, Reasons: c.Reasons, ByISBN: c.ByISBN, ISBNSource: c.ISBNSource})
	}
	return v, nil
}

// Match returns the matching state of one library book.
func (s *Service) Match(ctx context.Context, bookID int64) (MatchView, error) {
	m, err := s.Store.RQ.GetHCMatch(ctx, bookID)
	if err != nil {
		return MatchView{}, err
	}
	v, err := s.matchView(ctx, m)
	if err != nil {
		return v, err
	}
	b, err := s.Store.RQ.BookForMatching(ctx, bookID)
	if err != nil || !b.HardcoverID.Valid {
		return v, err
	}
	l, err := s.linkedShelf(ctx, b.HardcoverID.Int64)
	if errors.Is(err, errNotLinked) {
		return v, nil // not cached yet (fetched after a new link)
	}
	if err != nil {
		return v, err
	}
	v.Linked = &l
	return v, nil
}

// Matches pages through matches in the given states (oldest first, which
// is the order of a review queue).
func (s *Service) Matches(ctx context.Context, states []string, limit, offset int) ([]MatchView, error) {
	rows, err := s.Store.RQ.ListHCMatchesByState(ctx, dbq.ListHCMatchesByStateParams{
		States: states, Limit: int64(limit), Offset: int64(offset),
	})
	if err != nil {
		return nil, err
	}
	out := make([]MatchView, 0, len(rows))
	for _, r := range rows {
		v, err := s.matchView(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// SetMatch records the user's decision: link the library book to a
// Hardcover book (hcBookID > 0) or to none (hcBookID == 0, "rejected").
// Details of a chosen book that is not cached yet are fetched in a refresh.
func (s *Service) SetMatch(ctx context.Context, bookID, hcBookID int64) (MatchView, error) {
	return s.setMatch(ctx, bookID, hcBookID, nil)
}

// setMatch is SetMatch; also runs in its transaction, after the new link.
func (s *Service) setMatch(ctx context.Context, bookID, hcBookID int64, also func(*dbq.Queries, *sql.Tx) error) (MatchView, error) {
	if _, err := s.Store.RQ.BookForMatching(ctx, bookID); err != nil {
		return MatchView{}, err
	}
	old, err := s.Store.RQ.GetHCMatch(ctx, bookID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return MatchView{}, err
	}
	m := dbq.UpsertHCMatchParams{BookID: bookID, State: "rejected", Method: "manual", Candidates: old.Candidates, UpdatedAt: now(), Score: old.Score}
	if m.Candidates == "" {
		m.Candidates = "[]"
	}
	link := sql.NullInt64{}
	if hcBookID > 0 {
		m.State, m.Score = "confirmed", 1
		m.HcBookID = sql.NullInt64{Int64: hcBookID, Valid: true}
		link = m.HcBookID
	}
	var resolved, editions []int64
	err = s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		if err := q.UpsertHCMatch(ctx, m); err != nil {
			return err
		}
		if resolved, err = removeQuestions(ctx, q, bookID); err != nil {
			return err
		}
		if err := q.SetBookHardcoverID(ctx, dbq.SetBookHardcoverIDParams{HardcoverID: link, UpdatedAt: now(), ID: bookID}); err != nil {
			return err
		}
		if editions, err = store.LinkedEditions(ctx, tx, bookID); err != nil || also == nil {
			return err
		}
		return also(q, tx)
	})
	if err != nil {
		return MatchView{}, err
	}
	if s.Review != nil {
		s.Review.Resolved(resolved...)
		s.Review.Added(editions...)
	}
	// Apply (or take back) Hardcover's details in the background.
	s.applySoon([]int64{bookID})
	if hcBookID > 0 {
		if _, err := s.Store.RQ.GetHCBook(ctx, hcBookID); errors.Is(err, sql.ErrNoRows) && s.Client.HasToken() {
			// Not cached: fetch it in the background.
			go func() {
				bctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				if books, err := s.Client.Books(bctx, Interactive, []int64{hcBookID}); err == nil {
					_ = s.saveBooks(bctx, books)
					s.publish(Event{What: "matches", BookIDs: []int64{bookID}})
				}
			}()
		}
	}
	s.publish(Event{What: "matches", BookIDs: []int64{bookID}})
	s.publishLibrary([]int64{bookID})
	return s.Match(ctx, bookID)
}

// ---- small helpers ----

func now() time.Time { return time.Now().UTC() }

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func nullFloat(f *float64) sql.NullFloat64 {
	if f == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *f, Valid: true}
}

func nullTime(t *time.Time) sql.NullTime {
	if t == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: t.UTC(), Valid: true}
}

func floatP(f sql.NullFloat64) *float64 {
	if !f.Valid {
		return nil
	}
	return &f.Float64
}

func timeP(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
