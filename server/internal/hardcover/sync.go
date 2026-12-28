package hardcover

// Two-way sync of reading data between the library (reading_states) and
// Hardcover (hc_user_books, the cache of the user's shelves).
//
// Per linked book and field (status, progress, rating, started, finished)
// three values are compared: the library's, Hardcover's and the one both
// last agreed on (hc_sync_base). The side that differs from the agreed
// value changed; if both did, the conflict rule decides. Which fields go
// which way, when pushes happen and what happens to books on one side only
// are settings (syncsettings.go).
//
// Library changes are noticed by SQLite triggers on reading_states (any
// writer: the API, Kobo sync, ...), which put the book in hc_sync_queue.
// The sync loop drains the queue (instant, batched or manual), with retry
// and backoff for failed pushes. Hardcover changes arrive with the regular
// refresh (quick every 30 min), which compares the books whose Hardcover
// entry changed (every linked book on a full refresh).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"encoding/json"

	"bookserver/internal/jobs"
	"bookserver/internal/review"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// KindSync is the "Sync now" job; KindConflict the review item for a
// conflict under the "ask" rule.
const (
	KindSync     = "hardcover.sync"
	KindConflict = "hardcover.conflict"
)

// errReplan: values were taken over from Hardcover, which can change other
// library fields (read sets progress to 100 %); plan the pushes again.
var errReplan = errors.New("hardcover: compare again after taking over values")

// errStaleCache: the cached Hardcover entry was out of date and has been
// refreshed; compare again.
var errStaleCache = errors.New("hardcover: cached entry was out of date")

// errOldAnswer: Hardcover still shows the entry as it was before the status
// just sent. Nothing about the read can be sent yet; the retry looks again.
var errOldAnswer = errors.New("hardcover: the entry does not show the new status yet")

var (
	ErrSyncOff         = errors.New("two-way sync is turned off")
	ErrBadSyncSettings = errors.New("invalid sync settings")
)

// Timing of the sync loop (variables for tests).
var (
	syncTick     = 15 * time.Second
	syncDebounce = 10 * time.Second // edits within this window go out as one push
)

const syncLogKeep = 5000

var syncFields = []string{"status", "progress", "rating", "started", "finished"}

// ---- what is compared ----

type syncRow struct {
	BookID   int64
	HCBookID int64
	Title    string

	Local     map[string]string // field -> value ("" = none)
	HasRemote bool              // on a Hardcover shelf
	Remote    map[string]string
	RemoteRaw string // Hardcover status as it is (paused, ignored, ...)
	UBID      int64
	ReadID    int64
	// ReadFinished is the day that read was finished, also on a book put back
	// to want to read, whose dates Remote leaves out.
	ReadFinished string
	// EditionPages: of the edition on the shelf (0: unknown or none). Pages:
	// what Hardcover's percentage is a share of, else the edition's, else the book's.
	EditionPages int64
	Pages        float64
	RemotePages  int64 // Hardcover's progress as a page (0: none)
	RemoteAt     time.Time

	Base      map[string]*string // nil: never agreed
	RemovedAt time.Time          // when it was taken off Hardcover (base status "")
	Twin      int64              // not on the shelves, but the same book is, under this Hardcover id
	ChangedAt map[string]time.Time
	Conflicts map[string]conflictValues // open ones, as last recorded
}

// conflictValues are both sides of a conflict as the user is shown them.
type conflictValues struct{ Library, Hardcover string }

// SyncChange is one field going one way, planned or done.
type SyncChange struct {
	BookID    int64
	HCBookID  int64
	Title     string
	Field     string
	Direction string // toHardcover | fromHardcover | none
	From, To  string // the target side's value before, and after
	Outcome   string // planned | done | failed | skipped | conflict
	Message   string
}

func localDate(t sql.NullTime) string {
	if !t.Valid {
		return ""
	}
	return t.Time.In(time.Local).Format(time.DateOnly)
}

func remoteDate(t sql.NullTime) string {
	if !t.Valid {
		return ""
	}
	return t.Time.UTC().Format(time.DateOnly)
}

func pctStr(f sql.NullFloat64) string {
	if !f.Valid {
		return ""
	}
	// Rounded half up on the 6th decimal first: 0.575*100 is 57.4999… in
	// floating point and would round down.
	return strconv.Itoa(int(math.Round(math.Round(f.Float64*1e6) / 1e4)))
}

func ratingStr(f sql.NullFloat64) string {
	if !f.Valid || f.Float64 <= 0 {
		return ""
	}
	return strconv.FormatFloat(math.Round(f.Float64*2)/2, 'f', -1, 64)
}

// remoteStatus maps Hardcover's statuses to the library's: paused counts
// as reading, ignored as not on a shelf.
func remoteStatus(s string) string {
	switch s {
	case "paused":
		return "reading"
	case "ignored":
		return ""
	}
	return s
}

// agrees reports whether Hardcover has the library's value. Hardcover keeps
// progress as a page, so in a short book a percentage comes back rounded:
// what counts is whether the library's percent is the page Hardcover has.
func (r syncRow) agrees(field string) bool {
	l, rv := r.Local[field], r.Remote[field]
	if same(field, l, rv) {
		return true
	}
	if field != "progress" || l == "" || rv == "" || r.Pages <= 0 || r.RemotePages <= 0 && rv != "0" {
		return false
	}
	n, err := strconv.Atoi(l)
	return err == nil && pageAt(n, r.Pages) == int(r.RemotePages)
}

// pageAt is the page (or second) a whole percentage stands for.
func pageAt(percent int, total float64) int {
	return int(math.Round(float64(percent) / 100 * total))
}

// same compares two values of a field.
func same(field, a, b string) bool {
	if a == b {
		return true
	}
	switch field {
	case "rating":
		x, e1 := strconv.ParseFloat(a, 64)
		y, e2 := strconv.ParseFloat(b, 64)
		return e1 == nil && e2 == nil && math.Abs(x-y) < 0.01
	}
	return false
}

// qSyncRows reads the comparison's columns of the linked books that pass
// the filter (%s), in the preview's order.
const qSyncRows = `
SELECT b.id, b.title, b.hardcover_id,
       rs.status, rs.progress, rs.rating, rs.started_at, rs.finished_at,
       ub.user_book_id, ub.status, ub.rating, ub.progress, ub.started_at, ub.finished_at,
       ub.read_id, ub.edition_pages, ub.progress_pages, ub.remote_updated_at, hb.pages,
       sb.hc_book_id, sb.status, sb.progress, sb.rating, sb.started_on, sb.finished_on, sb.removed_at
FROM books b
LEFT JOIN reading_states rs ON rs.book_id = b.id
LEFT JOIN hc_user_books ub ON ub.hc_book_id = b.hardcover_id
LEFT JOIN hc_books hb ON hb.id = b.hardcover_id
LEFT JOIN hc_sync_base sb ON sb.book_id = b.id
WHERE b.hardcover_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM secondary_editions se WHERE se.book_id=b.id)
  AND hb.canonical_id IS NULL AND hb.missing_since IS NULL%s
ORDER BY b.sort_title, b.id`

// loadRow reads everything the comparison needs (ok false: book gone, not
// linked, or linked to a record merged or missing on Hardcover: gone.go).
func (s *Service) loadRow(ctx context.Context, bookID int64) (syncRow, bool, error) {
	if bookID <= 0 {
		return syncRow{}, false, nil
	}
	rows, err := s.loadRows(ctx, bookID)
	if err != nil || len(rows) == 0 {
		return syncRow{}, false, err
	}
	return rows[0], true, nil
}

// loadRows reads what the comparison needs for one book (bookID) or, with
// bookID 0, for every linked book (by title), in a fixed number of queries
// whatever the library's size: the sync and its preview share it.
func (s *Service) loadRows(ctx context.Context, bookID int64) ([]syncRow, error) {
	// One book: filtered by id, so each query uses its index; all books:
	// one pass over each table.
	filter := func(col string) (string, []any) {
		if bookID == 0 {
			return "", nil
		}
		return " AND " + col + " = ?", []any{bookID}
	}
	where, args := filter("b.id")
	q, err := s.Store.R.QueryContext(ctx, fmt.Sprintf(qSyncRows, where), args...)
	if err != nil {
		return nil, err
	}
	var out []syncRow
	for q.Next() {
		r, err := scanSyncRow(q)
		if err != nil {
			q.Close()
			return nil, err
		}
		out = append(out, r)
	}
	q.Close()
	if err := q.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	idx := make(map[int64]int, len(out))
	for i := range out {
		idx[out[i].BookID] = i
	}

	where, args = filter("book_id")
	q, err = s.Store.R.QueryContext(ctx, `SELECT book_id, field, changed_at FROM reading_changes WHERE 1`+where, args...)
	if err != nil {
		return nil, err
	}
	for q.Next() {
		var id int64
		var f string
		var t time.Time
		if err := q.Scan(&id, &f, &t); err != nil {
			q.Close()
			return nil, err
		}
		if i, ok := idx[id]; ok {
			out[i].ChangedAt[f] = t
		}
	}
	q.Close()
	if err := q.Err(); err != nil {
		return nil, err
	}

	q, err = s.Store.R.QueryContext(ctx, `SELECT book_id, field, coalesce(library_value, ''), coalesce(hardcover_value, '')
		FROM hc_sync_conflicts WHERE 1`+where, args...)
	if err != nil {
		return nil, err
	}
	for q.Next() {
		var id int64
		var f string
		var v conflictValues
		if err := q.Scan(&id, &f, &v.Library, &v.Hardcover); err != nil {
			q.Close()
			return nil, err
		}
		if i, ok := idx[id]; ok {
			out[i].Conflicts[f] = v
		}
	}
	q.Close()
	if err := q.Err(); err != nil {
		return nil, err
	}

	// Not on the shelves: the same book may be there under another
	// Hardcover record (duplicates.go). Then it is not added again.
	var missing []int64
	for _, r := range out {
		if !r.HasRemote {
			missing = append(missing, r.HCBookID)
		}
	}
	if len(missing) > 0 {
		twins, err := s.shelfTwins(ctx, missing)
		if err != nil {
			return nil, err
		}
		for i := range out {
			if !out[i].HasRemote {
				out[i].Twin = twins[out[i].HCBookID]
			}
		}
	}
	return out, nil
}

// scanSyncRow turns one row of qSyncRows into a syncRow (changes, conflicts
// and twin are filled in by loadRows).
func scanSyncRow(q *sql.Rows) (syncRow, error) {
	var (
		r                               syncRow
		hcID, ubID, readID, edPages, bp sql.NullInt64
		rPages                          sql.NullInt64
		lStatus                         sql.NullString
		lProg, lRating                  sql.NullFloat64
		lStart, lFinish                 sql.NullTime
		rStatus                         sql.NullString
		rRating, rProg                  sql.NullFloat64
		rStart, rFinish, rAt            sql.NullTime
		bHC                             sql.NullInt64
		bStatus, bProg, bRating, bS, bF sql.NullString
		bRemoved                        sql.NullTime
	)
	if err := q.Scan(&r.BookID, &r.Title, &hcID,
		&lStatus, &lProg, &lRating, &lStart, &lFinish,
		&ubID, &rStatus, &rRating, &rProg, &rStart, &rFinish, &readID, &edPages, &rPages, &rAt, &bp,
		&bHC, &bStatus, &bProg, &bRating, &bS, &bF, &bRemoved); err != nil {
		return r, err
	}
	r.HCBookID = hcID.Int64

	// "Unread" and "Want to read" are one status (owner, 2026-12-15):
	// every library book is at least want-to-read.
	st := lStatus.String
	if st == "unread" || st == "" {
		st = "want"
	}
	r.Local = map[string]string{
		"status": st, "progress": pctStr(lProg), "rating": ratingStr(lRating),
		"started": localDate(lStart), "finished": localDate(lFinish),
	}
	if st == "want" { // progress and dates of an unread book mean nothing
		r.Local["progress"], r.Local["started"], r.Local["finished"] = "", "", ""
	}

	r.Remote = map[string]string{"status": "", "progress": "", "rating": "", "started": "", "finished": ""}
	if ubID.Valid {
		r.HasRemote = true
		r.UBID, r.ReadID = ubID.Int64, readID.Int64
		r.RemoteRaw, r.ReadFinished = rStatus.String, remoteDate(rFinish)
		r.Remote = map[string]string{
			"status": remoteStatus(rStatus.String), "progress": pctStr(rProg), "rating": ratingStr(rRating),
			"started": remoteDate(rStart), "finished": remoteDate(rFinish),
		}
		if r.Remote["status"] == "" || r.Remote["status"] == "want" {
			r.Remote["progress"], r.Remote["started"], r.Remote["finished"] = "", "", ""
		}
		if rAt.Valid {
			r.RemoteAt = rAt.Time
		}
	}
	if r.HasRemote && st == "read" && r.Remote["status"] == "read" {
		// Read on both sides: progress means nothing more. Hardcover may
		// have no read entry at all; pushing "100 %" would make one up.
		r.Local["progress"] = r.Remote["progress"]
	}
	r.EditionPages, r.RemotePages = edPages.Int64, rPages.Int64
	switch {
	case rPages.Int64 > 0 && rProg.Float64 > 0 && rProg.Float64 < 1:
		// The total Hardcover worked the percentage out with: another
		// edition's when ours has no pages (sendProgress).
		r.Pages = float64(rPages.Int64) / rProg.Float64
	case r.EditionPages > 0:
		r.Pages = float64(r.EditionPages)
	default:
		r.Pages = float64(bp.Int64)
	}

	r.Base = map[string]*string{}
	if bHC.Valid && bHC.Int64 == r.HCBookID {
		for f, v := range map[string]sql.NullString{"status": bStatus, "progress": bProg, "rating": bRating, "started": bS, "finished": bF} {
			if v.Valid {
				r.Base[f] = &v.String
			}
		}
		if bRemoved.Valid {
			r.RemovedAt = bRemoved.Time
		}
	}
	r.ChangedAt = map[string]time.Time{}
	r.Conflicts = map[string]conflictValues{}
	return r, nil
}

// ---- deciding ----

type syncPlan struct {
	Changes []SyncChange      // pushes, pulls, skips, conflicts
	Agreed  map[string]string // fields that are equal now: the new base
}

func (p syncPlan) has(dir, outcome string) bool {
	for _, c := range p.Changes {
		if c.Direction == dir && c.Outcome == outcome {
			return true
		}
	}
	return false
}

// plan decides, per field, what should happen. It changes nothing.
func plan(r syncRow, st SyncSettings) syncPlan {
	p := syncPlan{Agreed: map[string]string{}}
	// Off the Hardcover shelves after being compared there: taken off now
	// (the status pull of "" below records that) or earlier (agreed on "").
	// The library keeps all its values and nothing is pushed, so the book
	// is not added again, unless its status changed here after it was
	// taken off: the newer change wins and the book goes back to Hardcover
	// as on its first comparison (owner, 2026-12-17).
	offHardcover := r.Remote["status"] == "" && r.Base["status"] != nil
	if offHardcover && *r.Base["status"] == "" && r.ChangedAt["status"].After(r.RemovedAt) {
		r.Base, offHardcover = map[string]*string{}, false
	}
	add := func(field, dir, outcome, msg string) {
		c := SyncChange{BookID: r.BookID, HCBookID: r.HCBookID, Title: r.Title, Field: field,
			Direction: dir, Outcome: outcome, Message: msg}
		if dir == DirFrom {
			c.From, c.To = r.Local[field], r.Remote[field]
		} else {
			c.From, c.To = r.Remote[field], r.Local[field]
		}
		p.Changes = append(p.Changes, c)
	}
	for _, f := range syncFields {
		dir := st.direction(f)
		if dir == DirOff || (offHardcover && f != "status") {
			continue
		}
		l, rv := r.Local[f], r.Remote[f]
		if r.agrees(f) {
			p.Agreed[f] = l
			continue
		}
		var lc, rc bool
		if b := r.Base[f]; b != nil {
			lc, rc = !same(f, l, *b), !same(f, rv, *b)
		} else {
			// Never compared: a side that has nothing takes the other's
			// value; both having one is a conflict. A library book that is
			// only "want to read" yields to any Hardcover status.
			lc, rc = l != "", rv != ""
			if f == "status" && l == "want" && rv != "" {
				lc = false
			}
		}
		if f == "status" && offHardcover && *r.Base[f] == "" {
			// Taken off the Hardcover shelves on purpose: do not add it again.
			p.Agreed[f] = ""
			continue
		}
		canPush := dir == DirBoth || dir == DirTo
		canPull := dir == DirBoth || dir == DirFrom
		if f == "status" && st.StatusFromHardcover == "readOnly" && rv != "read" {
			canPull = false
		}
		way := ""
		switch {
		case lc && rc:
			switch {
			case canPush && canPull:
				if _, open := r.Conflicts[f]; open {
					add(f, "none", "conflict", "waiting for your decision")
					continue
				}
				switch st.Conflicts {
				case "hardcover":
					way = DirFrom
				case "library":
					way = DirTo
				case "ask":
					add(f, "none", "conflict", "changed on both sides")
					continue
				default: // newest
					if r.RemoteAt.After(r.ChangedAt[f]) {
						way = DirFrom
					} else {
						way = DirTo
					}
				}
			case canPush:
				way = DirTo
			case canPull:
				way = DirFrom
			}
		case lc && canPush:
			way = DirTo
		case rc && canPull:
			way = DirFrom
		}
		if way == "" {
			continue
		}
		if f == "status" && offHardcover && way == DirTo {
			// Taken off there and changed here since, and the library wins:
			// back as on a first comparison, with all its values. Against the
			// old agreement the new entry's missing rating and dates would
			// look removed on Hardcover and be cleared here too.
			r.Base = map[string]*string{}
			return plan(r, st)
		}
		if way == DirTo {
			switch {
			case !r.HasRemote && r.Twin != 0:
				add(f, DirTo, "skipped", "possible duplicate on Hardcover: this book is on your shelves under another Hardcover record")
				continue
			case !r.HasRemote && !st.AddToHardcover:
				add(f, DirTo, "skipped", "not on your Hardcover shelves; adding is off")
				continue
			}
		}
		add(f, way, "planned", "")
	}
	return p
}

// ---- doing ----

// syncBook compares one book and carries out the plan. allowPush false
// applies pulls only (batched and manual push mode); pending reports pushes left.
func (s *Service) syncBook(ctx context.Context, bookID int64, st SyncSettings, allowPush bool) (pending bool, err error) {
	for pass := 0; ; pass++ {
		pending, err = s.syncBookOnce(ctx, bookID, st, allowPush)
		if pass < 2 && (errors.Is(err, errStaleCache) || errors.Is(err, errReplan)) {
			continue
		}
		return pending, err
	}
}

func (s *Service) syncBookOnce(ctx context.Context, bookID int64, st SyncSettings, allowPush bool) (pending bool, err error) {
	// Hardcover's progress may be taken over once (seed.go); again after
	// status pulls below.
	if _, err := s.SeedProgress(ctx, bookID, st); err != nil {
		return false, err
	}
	r, ok, err := s.loadRow(ctx, bookID)
	if err != nil || !ok {
		return false, err
	}
	p := plan(r, st)
	var pulls, pushes, notes []SyncChange
	for _, c := range p.Changes {
		switch {
		case c.Outcome == "planned" && c.Direction == DirFrom:
			pulls = append(pulls, c)
		case c.Outcome == "planned" && c.Direction == DirTo:
			pushes = append(pushes, c)
		default:
			notes = append(notes, c)
		}
	}
	base := map[string]string{}
	for f, v := range p.Agreed {
		base[f] = v
	}

	if err := s.recordConflicts(ctx, r, p); err != nil {
		return false, err
	}

	if len(pulls) > 0 {
		if err := s.applyPulls(ctx, r, pulls); err != nil {
			return false, err
		}
		for i := range pulls {
			base[pulls[i].Field] = pulls[i].To
			pulls[i].Outcome = "done"
		}
		// A status just taken over may allow the progress seed (seed.go).
		seeded, err := s.SeedProgress(ctx, bookID, st)
		if err != nil {
			return false, err
		}
		if len(pushes) > 0 || len(seeded) > 0 {
			// Record what was taken over, then plan the pushes against the
			// library as it is now.
			if err := s.saveBase(ctx, r, base); err != nil {
				return false, err
			}
			s.writeLog(ctx, pulls)
			s.publishLibrary([]int64{bookID})
			s.closeRated(ctx, bookID)
			return false, errReplan
		}
	}
	// Skips are logged once per value, not on every comparison.
	notes = s.newNotes(ctx, notes)

	var pushErr error
	if len(pushes) > 0 && !allowPush {
		pending = true
		pushes = nil
	}
	if len(pushes) > 0 {
		var final *UserBook
		final, pushErr = s.applyPushes(ctx, r, pushes, st)
		if errors.Is(pushErr, errStaleCache) {
			return false, pushErr // nothing was sent; compare again with the fresh entry
		}
		for i := range pushes {
			if pushErr != nil {
				pushes[i].Outcome, pushes[i].Message = "failed", pushErr.Error()
				continue
			}
			if pushes[i].Outcome == "skipped" {
				continue
			}
			pushes[i].Outcome = "done"
			if pushes[i].Message == "" {
				base[pushes[i].Field] = pushes[i].To
			}
		}
		if pushErr == nil {
			keepPushed(final, r, pushes)
			if err := s.saveRemote(ctx, r.HCBookID, final); err != nil {
				return pending, err
			}
		}
		// What could not be sent is a note like any other skip.
		pushes = slices.DeleteFunc(pushes, func(c SyncChange) bool {
			if c.Outcome != "skipped" {
				return false
			}
			notes = append(notes, s.newNotes(ctx, []SyncChange{c})...)
			return true
		})
	}

	if err := s.saveBase(ctx, r, base); err != nil {
		return pending, err
	}
	all := append(append(pulls, pushes...), notes...)
	s.writeLog(ctx, all)
	if len(all) > 0 {
		s.publish(Event{What: "sync", BookIDs: []int64{bookID}})
	}
	if len(pulls) > 0 {
		s.publishLibrary([]int64{bookID})
		s.closeRated(ctx, bookID)
	}
	if pushErr != nil {
		return pending, pushErr
	}
	waits, err := s.pushReview(ctx, bookID, st, allowPush)
	return pending || waits, err
}

// applyPulls writes Hardcover's values into the library, keeping the
// library's own rules for a status (read: progress 100 %, ...).
func (s *Service) applyPulls(ctx context.Context, r syncRow, pulls []SyncChange) error {
	t := now()
	return s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
		var (
			status         = "want"
			progress, rate sql.NullFloat64
			started, fin   sql.NullTime
		)
		err := tx.QueryRowContext(ctx, `SELECT status, progress, rating, started_at, finished_at
			FROM reading_states WHERE book_id = ?`, r.BookID).Scan(&status, &progress, &rate, &started, &fin)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		day := func(v string) sql.NullTime {
			d, err := time.ParseInLocation(time.DateOnly, v, time.Local)
			if v == "" || err != nil {
				return sql.NullTime{}
			}
			return sql.NullTime{Time: d.Add(12 * time.Hour).UTC(), Valid: true}
		}
		before := status
		vals := map[string]string{}
		for _, c := range pulls {
			vals[c.Field] = c.To
		}
		if v, ok := vals["status"]; ok && v == "" {
			// Taken off the Hardcover shelves: the library keeps its status
			// (the agreed value becomes "none", so it is not added again).
			delete(vals, "status")
		}
		if v, ok := vals["status"]; ok {
			prev := status
			status = v
			switch v {
			case "unread", "want":
				progress, started, fin = sql.NullFloat64{}, sql.NullTime{}, sql.NullTime{}
			// Dates come from Hardcover as it has them, never "today": a
			// made-up date would be pushed back to Hardcover as a change
			// (books read there without a finish date got today's date).
			case "reading":
				if prev == "read" {
					// Reading again, as when it is started again here: the
					// old read's progress and start go, and the start is
					// Hardcover's, or none (BS-10).
					progress, started = sql.NullFloat64{}, day(r.Remote["started"])
				} else if d := day(r.Remote["started"]); d.Valid {
					started = d
				}
				fin = sql.NullTime{}
			case "read":
				progress = sql.NullFloat64{Float64: 1, Valid: true}
				started, fin = day(r.Remote["started"]), day(r.Remote["finished"])
			}
		}
		if v, ok := vals["progress"]; ok {
			if n, err := strconv.Atoi(v); err == nil {
				progress = sql.NullFloat64{Float64: float64(n) / 100, Valid: true}
			} else {
				progress = sql.NullFloat64{}
			}
		}
		if v, ok := vals["rating"]; ok {
			f, err := strconv.ParseFloat(v, 64)
			rate = sql.NullFloat64{Float64: f, Valid: err == nil && f > 0}
		}
		if v, ok := vals["started"]; ok {
			started = day(v)
		}
		if v, ok := vals["finished"]; ok {
			fin = day(v)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO reading_states
				(book_id, status, progress, rating, started_at, finished_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (book_id) DO UPDATE SET status = excluded.status, progress = excluded.progress,
				rating = excluded.rating, started_at = excluded.started_at,
				finished_at = excluded.finished_at, updated_at = excluded.updated_at`,
			r.BookID, status, progress, rate, started, fin, t); err != nil {
			return err
		}
		if status != before { // as store.UpdateReadingStateTx does
			var from *time.Time
			if status == "reading" {
				if from = &t; started.Valid {
					from = &started.Time
				}
			}
			if err := store.SettleLooksTx(ctx, tx, r.BookID, from); err != nil {
				return err
			}
		}
		// The trigger queued the book for this very change; nothing to push.
		_, err = tx.ExecContext(ctx, `DELETE FROM hc_sync_queue WHERE book_id = ? AND queued_at = ? AND attempts = 0`, r.BookID, t)
		return err
	})
}

// applyPushes sends the library's values to Hardcover and returns the
// entry as Hardcover has it afterwards (nil when it was removed).
func (s *Service) applyPushes(ctx context.Context, r syncRow, pushes []SyncChange, st SyncSettings) (*UserBook, error) {
	want := map[string]bool{}
	for _, c := range pushes {
		want[c.Field] = true
	}
	me, err := s.account(ctx)
	if err != nil {
		return nil, err
	}
	status := r.RemoteRaw
	if want["status"] || !r.HasRemote {
		status = r.Local["status"]
	}
	ubID := r.UBID
	refetch := false

	book := map[string]any{}
	if want["status"] || !r.HasRemote || want["rating"] {
		// Hardcover marks a book read when it gets a rating alone, so the
		// status always goes along.
		book["status_id"] = StatusID(status)
	}
	if want["rating"] {
		if v, err := strconv.ParseFloat(r.Local["rating"], 64); err == nil && v > 0 {
			book["rating"] = v
		} else {
			book["rating"] = nil
		}
	}
	if !r.HasRemote {
		// The cache may be behind (shelved on Hardcover since the last
		// fetch), and adding a book that is there overwrites its status:
		// look first, and compare again with what is there.
		if ub, found, err := s.Client.UserBookForBook(ctx, me.ID, r.HCBookID); err != nil {
			return nil, err
		} else if found {
			if err := s.saveRemote(ctx, r.HCBookID, &ub); err != nil {
				return nil, err
			}
			return nil, errStaleCache
		}
		id, err := s.Client.InsertUserBook(ctx, r.HCBookID, book)
		if err != nil || id == 0 {
			// Maybe it is there already (a retry after a lost response).
			ub, found, ferr := s.Client.UserBookForBook(ctx, me.ID, r.HCBookID)
			if ferr != nil || !found {
				if err == nil {
					err = errors.New("hardcover: add book returned no id")
				}
				return nil, err
			}
			id = ub.ID
			if err := s.Client.UpdateUserBook(ctx, id, book); err != nil {
				return nil, err
			}
		}
		ubID, refetch = id, true
		if !want["progress"] && !want["started"] && !want["finished"] && !want["status"] || status == "want" && !want["rating"] {
			// Nothing on reads to do: what Hardcover has is what we sent.
			t := now()
			ub := UserBook{ID: id, BookID: r.HCBookID, Status: status, UpdatedAt: &t, DateAdded: &t}
			if v, ok := book["rating"].(float64); ok {
				ub.Rating = &v
			}
			if status == "want" {
				return &ub, nil
			}
		}
	} else if len(book) > 0 {
		if !want["status"] {
			// The status only goes along with the rating, and the cached one
			// may be older than Hardcover's: look first, and compare again if
			// it was changed there (BS-21). An answer not newer than the cache
			// may be a late one from before our own last push: no change.
			ub, found, err := s.Client.UserBook(ctx, ubID)
			if err != nil {
				return nil, err
			}
			if found && ub.Status != r.RemoteRaw && ub.UpdatedAt != nil && ub.UpdatedAt.After(r.RemoteAt) {
				if err := s.saveRemote(ctx, r.HCBookID, &ub); err != nil {
					return nil, err
				}
				return nil, errStaleCache
			}
		}
		if err := s.Client.UpdateUserBook(ctx, ubID, book); err != nil {
			return nil, err
		}
		refetch = want["status"]
	}

	readFields := want["progress"] || want["started"] || want["finished"]
	var cur UserBook
	status = remoteStatus(status) // paused is reading
	// The read in the cache was finished before this one began (its status may
	// have been sent earlier, without the dates): look which read is there now.
	again := readFields && r.ReadFinished != "" &&
		(status == "reading" || status == "dnf" && r.Local["started"] > r.ReadFinished)
	// Without pages it takes the edition as it is now to know what to send.
	noPages := want["progress"] && r.Local["progress"] != "" && r.EditionPages <= 0
	if refetch || again || (readFields && r.ReadID == 0) || !readFields || noPages {
		// A status just sent as reading or read makes Hardcover open a read,
		// which may not be there at once. Adding one then would leave two.
		opens := refetch && readFields && (status == "reading" || status == "read")
		ub, found, err := s.settledUserBook(ctx, ubID, func(ub UserBook) bool {
			if !readFields {
				return showsPushed(ub, r, pushes)
			}
			return (!opens || remoteStatus(ub.Status) == status && ub.ReadID != 0) && !earlierRead(ub, r, status)
		})
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, errors.New("hardcover: the entry vanished while syncing")
		}
		cur = ub
		if !readFields {
			return &cur, nil
		}
		earlier := earlierRead(ub, r, status)
		if (opens || earlier) && remoteStatus(ub.Status) != status {
			return nil, fmt.Errorf("%w (it shows %q)", errOldAnswer, ub.Status)
		}
		if earlier { // the status arrived and no read was opened for it
			cur.ReadID, cur.StartedAt, cur.FinishedAt = 0, nil, nil
			cur.Progress, cur.ProgressPages, cur.ProgressSecs = nil, nil, nil
		}
	} else {
		cur = UserBook{ID: ubID, ReadID: r.ReadID}
		if r.EditionPages > 0 {
			n := int(r.EditionPages)
			cur.EditionPages = &n
		}
		cur.StartedAt, cur.FinishedAt = dateP(r.Remote["started"]), dateP(r.Remote["finished"])
	}
	if status == "read" && !want["status"] && want["started"] && want["finished"] &&
		r.Remote["finished"] != "" && r.Local["started"] > r.Remote["finished"] {
		// Read again from start to finish before Hardcover heard of it: that is
		// another read, the one there keeps its dates.
		cur.ReadID, cur.StartedAt, cur.FinishedAt = 0, nil, nil
	}

	read := map[string]any{}
	for _, f := range []string{"started", "finished"} {
		if !want[f] {
			continue
		}
		v := r.Local[f]
		have := cur.StartedAt
		if f == "finished" {
			have = cur.FinishedAt
		}
		if have == nil || have.UTC().Format(time.DateOnly) != v {
			if v == "" {
				read[f+"_at"] = nil
			} else {
				read[f+"_at"] = v
			}
		}
	}
	giveBack := int64(0)
	if want["progress"] {
		sent := false
		if giveBack, sent, err = s.readProgress(ctx, r, cur, read); err != nil {
			return nil, err
		}
		if !sent {
			for i := range pushes {
				if pushes[i].Field == "progress" {
					pushes[i].Outcome, pushes[i].Message = "skipped", "Hardcover has no page count for any edition of this book"
				}
			}
		}
	}
	if len(read) > 0 {
		readID := cur.ReadID
		if readID == 0 {
			if readID, err = s.Client.InsertUserBookRead(ctx, ubID, read); err != nil {
				return nil, err
			}
		} else if err := s.Client.UpdateUserBookRead(ctx, readID, read); err != nil {
			return nil, err
		}
		if giveBack != 0 {
			if err := s.Client.UpdateUserBookRead(ctx, readID, map[string]any{"edition_id": giveBack}); err != nil {
				return nil, err
			}
		}
	}
	pages, pagesSent := read["progress_pages"].(int)
	secs, secsSent := read["progress_seconds"].(int)
	ub, found, err := s.settledUserBook(ctx, ubID, func(ub UserBook) bool {
		return showsPushed(ub, r, pushes) && (!pagesSent || intOf(ub.ProgressPages) == pages) && (!secsSent || intOf(ub.ProgressSecs) == secs) &&
			(giveBack == 0 || ub.EditionID == giveBack)
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errors.New("hardcover: the entry vanished while syncing")
	}
	if giveBack != 0 { // not the borrowed one: pages for ours would be dropped
		ub.EditionID, ub.EditionPages, ub.EditionSecs = giveBack, nil, nil
	}
	// As keepPushed: an old answer must not hide that this was sent, or the
	// way back to the old percentage would look like no change.
	if n, err := strconv.Atoi(r.Local["progress"]); err == nil {
		if pagesSent && intOf(ub.ProgressPages) != pages {
			ub.ProgressPages, ub.Progress = &pages, ptrTo(float64(n)/100)
		}
		if secsSent && intOf(ub.ProgressSecs) != secs {
			ub.ProgressSecs, ub.Progress = &secs, ptrTo(float64(n)/100)
		}
	}
	return &ub, nil
}

func ptrTo[T any](v T) *T { return &v }

func intOf(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// readProgress puts the library's progress into read, in what the edition on
// the shelf counts in: pages, or seconds for an audiobook. Hardcover drops
// pages sent for an edition without any, so for one with neither, the
// progress goes out on another edition of the book and giveBack is the one to
// set again afterwards; Hardcover keeps the progress (checked live
// 2026-12-20). Should that last step fail, the retry finds an edition with
// pages. sent is false when no edition has pages.
func (s *Service) readProgress(ctx context.Context, r syncRow, cur UserBook, read map[string]any) (giveBack int64, sent bool, err error) {
	if r.Local["progress"] == "" {
		read["progress_pages"] = nil
		if cur.ProgressSecs != nil {
			read["progress_seconds"] = nil
		}
		return 0, true, nil
	}
	n, err := strconv.Atoi(r.Local["progress"])
	if err != nil {
		return 0, false, err
	}
	if cur.EditionPages != nil {
		if pp := pageAt(n, float64(*cur.EditionPages)); cur.ProgressPages == nil || *cur.ProgressPages != pp {
			read["progress_pages"] = pp
		}
		return 0, true, nil
	}
	if cur.EditionSecs != nil {
		if sec := pageAt(n, float64(*cur.EditionSecs)); cur.ProgressSecs == nil || *cur.ProgressSecs != sec {
			read["progress_seconds"] = sec
		}
		return 0, true, nil
	}
	if n == 100 { // a finished read needs no page
		return 0, true, nil
	}
	id, pages, err := s.Client.PagedEdition(ctx, r.HCBookID)
	if err != nil || id == 0 {
		return 0, false, err
	}
	read["edition_id"], read["progress_pages"] = id, pageAt(n, float64(pages))
	return cur.EditionID, true, nil
}

// showsPushed reports whether the entry already has the values just sent.
func showsPushed(ub UserBook, r syncRow, pushes []SyncChange) bool {
	c := ub
	keepPushed(&c, r, pushes)
	day := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format(time.DateOnly)
	}
	rating := func(f *float64) float64 {
		if f == nil {
			return 0
		}
		return *f
	}
	return c.Status == ub.Status && rating(c.Rating) == rating(ub.Rating) &&
		day(c.StartedAt) == day(ub.StartedAt) && day(c.FinishedAt) == day(ub.FinishedAt)
}

// keepPushed puts the values Hardcover just accepted into the entry that is
// about to be cached. They are recorded as agreed, so caching an old answer
// instead would look like a change made on Hardcover, and the next comparison
// would take it back into the library (seen live 2026-12-19: a book just
// finished went back to "want to read").
func keepPushed(ub *UserBook, r syncRow, pushes []SyncChange) {
	if ub == nil {
		return
	}
	for _, c := range pushes {
		v := r.Local[c.Field]
		switch c.Field {
		case "status":
			if remoteStatus(ub.Status) != v {
				ub.Status = v
			}
		case "rating":
			ub.Rating = nil
			if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
				ub.Rating = &f
			}
		case "started":
			ub.StartedAt = dateP(v)
		case "finished":
			ub.FinishedAt = dateP(v)
		}
	}
}

// earlierRead reports whether the read an entry shows is one finished before
// the reading that status is about, so its dates and pages must stay: the
// answer is an old one, or Hardcover opened no read for the new reading.
func earlierRead(ub UserBook, r syncRow, status string) bool {
	if ub.ReadID == 0 || ub.FinishedAt == nil {
		return false
	}
	if status == "reading" {
		return true
	}
	if ub.ReadID != r.ReadID || r.ReadFinished == "" {
		return false // finished by the status just sent
	}
	return remoteStatus(ub.Status) != status || r.Local["started"] > r.ReadFinished
}

// settleWaits are the pauses between looks at an entry that does not show
// our change yet (variable for tests).
var settleWaits = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

// settledUserBook fetches a shelf entry after a change to it. Hardcover may
// answer with the entry as it was for a moment (seen live 2026-12-19), so it
// looks again until settled says yes, and returns the last answer anyway.
func (s *Service) settledUserBook(ctx context.Context, ubID int64, settled func(UserBook) bool) (UserBook, bool, error) {
	for i := 0; ; i++ {
		ub, found, err := s.Client.UserBook(ctx, ubID)
		if err != nil || !found || settled(ub) || i == len(settleWaits) {
			return ub, found, err
		}
		select {
		case <-ctx.Done():
			return ub, found, ctx.Err()
		case <-time.After(settleWaits[i]):
		}
	}
}

func dateP(v string) *time.Time {
	if v == "" {
		return nil
	}
	t, err := time.Parse(time.DateOnly, v)
	if err != nil {
		return nil
	}
	return &t
}

// account is the Hardcover user the token belongs to (from the cache).
func (s *Service) account(ctx context.Context) (User, error) {
	var me User
	if v, _ := s.setting(ctx, keyUser); v != "" {
		_ = jsonUnmarshal(v, &me)
	}
	if me.ID != 0 {
		return me, nil
	}
	// Only reached before any full refresh recorded the account; the sync
	// itself waits for one (cacheReady), so there is no old account's data
	// to drop here. This runs under syncMu, so it must not call switchUser.
	me, err := s.Client.Me(ctx)
	if err != nil {
		return me, err
	}
	b, _ := json.Marshal(me)
	return me, s.putSetting(ctx, keyUser, string(b))
}

// saveRemote stores Hardcover's entry after a push (nil: removed).
func (s *Service) saveRemote(ctx context.Context, hcBookID int64, ub *UserBook) error {
	if ub == nil {
		_, err := s.Store.W.ExecContext(ctx, `DELETE FROM hc_user_books WHERE hc_book_id = ?`, hcBookID)
		return err
	}
	return s.Store.WQ.UpsertHCUserBook(ctx, userBookParams(*ub, now()))
}

// saveBase records the values both sides agree on now; fields not given
// keep their earlier agreement.
func (s *Service) saveBase(ctx context.Context, r syncRow, agreed map[string]string) error {
	if len(agreed) == 0 {
		return nil
	}
	col := map[string]sql.NullString{}
	for _, f := range syncFields {
		if v, ok := agreed[f]; ok {
			col[f] = sql.NullString{String: v, Valid: true}
		} else if b := r.Base[f]; b != nil {
			col[f] = sql.NullString{String: *b, Valid: true}
		}
	}
	// removed_at: when the agreement became "not on Hardcover"; kept while
	// it stays so, cleared once the book is on Hardcover again.
	var removedAt sql.NullTime
	if st := col["status"]; st.Valid && st.String == "" {
		removedAt = sql.NullTime{Time: now(), Valid: true}
		if b := r.Base["status"]; b != nil && *b == "" && !r.RemovedAt.IsZero() {
			removedAt.Time = r.RemovedAt
		}
	}
	_, err := s.Store.W.ExecContext(ctx, `INSERT INTO hc_sync_base
			(book_id, hc_book_id, status, progress, rating, started_on, finished_on, synced_at, removed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (book_id) DO UPDATE SET hc_book_id = excluded.hc_book_id, status = excluded.status,
			progress = excluded.progress, rating = excluded.rating, started_on = excluded.started_on,
			finished_on = excluded.finished_on, synced_at = excluded.synced_at, removed_at = excluded.removed_at`,
		r.BookID, r.HCBookID, col["status"], col["progress"], col["rating"], col["started"], col["finished"], now(), removedAt)
	return err
}

// recordConflicts keeps hc_sync_conflicts and the review item in step with
// the plan: new conflicts are added, settled ones removed, and open ones get
// the current values, which are the ones a decision applies.
func (s *Service) recordConflicts(ctx context.Context, r syncRow, p syncPlan) error {
	open := map[string]SyncChange{}
	for _, c := range p.Changes {
		if c.Outcome == "conflict" {
			open[c.Field] = c
		}
	}
	changed := len(open) != len(r.Conflicts) // which fields are open
	moved := map[string]conflictValues{}     // open before, with other values
	for f := range open {
		v := conflictValues{r.Local[f], r.Remote[f]}
		if old, ok := r.Conflicts[f]; !ok {
			changed = true
		} else if old != v {
			moved[f] = v
		}
	}
	if !changed && len(moved) == 0 {
		return nil
	}
	var added, resolved []int64
	err := s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		for f := range r.Conflicts {
			if _, ok := open[f]; !ok {
				if _, err := tx.ExecContext(ctx, `DELETE FROM hc_sync_conflicts WHERE book_id = ? AND field = ?`, r.BookID, f); err != nil {
					return err
				}
			}
		}
		for f, v := range moved {
			// Only an update: it may have been decided meanwhile.
			if _, err := tx.ExecContext(ctx, `UPDATE hc_sync_conflicts SET library_value = ?, hardcover_value = ?
				WHERE book_id = ? AND field = ?`, v.Library, v.Hardcover, r.BookID, f); err != nil {
				return err
			}
		}
		if !changed {
			return nil // the review item is there already
		}
		for f := range open {
			if _, ok := r.Conflicts[f]; ok {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO hc_sync_conflicts (book_id, field, library_value, hardcover_value, detected_at)
				VALUES (?, ?, ?, ?, ?) ON CONFLICT (book_id, field) DO UPDATE SET library_value = excluded.library_value,
				hardcover_value = excluded.hardcover_value, detected_at = excluded.detected_at`,
				r.BookID, f, r.Local[f], r.Remote[f], now()); err != nil {
				return err
			}
		}
		if len(open) == 0 {
			ids, err := review.RemoveTx(ctx, q, KindConflict, r.BookID)
			resolved = ids
			return err
		}
		item, err := review.AddTx(ctx, q, review.Item{Kind: KindConflict, BookID: r.BookID, Reason: "both"})
		added = []int64{item.ID}
		return err
	})
	if err == nil && s.Review != nil {
		s.Review.Added(added...)
		s.Review.Resolved(resolved...)
	}
	return err
}

// ConflictKind is the review kind for conflicts under the "ask" rule.
func (s *Service) ConflictKind() review.Kind {
	return review.Kind{
		Actions: []string{"keepLibrary", "keepHardcover"},
		Resolve: func(ctx context.Context, item dbq.ReviewItem, d review.Decision) (int64, error) {
			return 0, s.ResolveConflict(ctx, item.BookID, d.Action == "keepLibrary", d.Seen)
		},
	}
}

// ResolveConflict settles a book's conflicts: the chosen side's values go
// to the other side on the next comparison (started right away). seen are
// the values the user decided on (nil: unknown); when they are not the
// current ones, nothing is settled, the conflict gets the current values and
// the answer is review.ErrStale.
func (s *Service) ResolveConflict(ctx context.Context, bookID int64, keepLibrary bool, seen []review.SeenValue) error {
	r, ok, err := s.loadRow(ctx, bookID)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if seen != nil && !seenCurrent(r, seen) {
		st, err := s.SyncSettings(ctx)
		if err != nil {
			return err
		}
		if err := s.recordConflicts(ctx, r, plan(r, st)); err != nil {
			return err
		}
		s.publish(Event{What: "sync", BookIDs: []int64{bookID}})
		return review.ErrStale
	}
	// Keeping the library's status of a book that is off the Hardcover
	// shelves puts it back there. "None" must not become the agreed status:
	// that is how a removal is remembered, and it would stay off. Without any
	// agreement the next comparison adds it like a first one, and a failed
	// try is simply made again.
	_, statusOpen := r.Conflicts["status"]
	restore := keepLibrary && statusOpen && r.Remote["status"] == ""
	base := map[string]string{}
	for f := range r.Conflicts {
		if restore {
			break
		}
		// The losing side's value becomes the agreed one, so only the
		// winning side counts as changed.
		if keepLibrary {
			base[f] = r.Remote[f]
		} else {
			base[f] = r.Local[f]
		}
	}
	if err := s.saveBase(ctx, r, base); err != nil {
		return err
	}
	var resolved []int64
	err = s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		if restore {
			if _, err := tx.ExecContext(ctx, `DELETE FROM hc_sync_base WHERE book_id = ?`, bookID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM hc_sync_conflicts WHERE book_id = ?`, bookID); err != nil {
			return err
		}
		ids, err := review.RemoveTx(ctx, q, KindConflict, bookID)
		resolved = ids
		return err
	})
	if err != nil {
		return err
	}
	if s.Review != nil {
		s.Review.Resolved(resolved...)
	}
	if err := s.queueBooks(ctx, []int64{bookID}); err != nil {
		return err
	}
	s.wake()
	return nil
}

// seenCurrent reports whether seen is exactly the book's open conflicts with
// the values both sides have now.
func seenCurrent(r syncRow, seen []review.SeenValue) bool {
	fields := map[string]bool{}
	for _, v := range seen {
		if _, open := r.Conflicts[v.Field]; !open || v.Library != r.Local[v.Field] || v.Hardcover != r.Remote[v.Field] {
			return false
		}
		fields[v.Field] = true
	}
	return len(fields) == len(r.Conflicts)
}

// newNotes drops skip notes that were already logged with the same value.
func (s *Service) newNotes(ctx context.Context, notes []SyncChange) []SyncChange {
	var out []SyncChange
	for _, c := range notes {
		var last sql.NullString
		_ = s.Store.R.QueryRowContext(ctx, `SELECT outcome || '|' || coalesce(new_value, '') || '|' || coalesce(old_value, '')
			FROM hc_sync_log WHERE book_id = ? AND field = ? ORDER BY id DESC LIMIT 1`, c.BookID, c.Field).Scan(&last)
		if last.String == c.Outcome+"|"+c.To+"|"+c.From {
			continue
		}
		out = append(out, c)
	}
	return out
}

func (s *Service) writeLog(ctx context.Context, cs []SyncChange) {
	if len(cs) == 0 {
		return
	}
	for _, c := range cs {
		logChange(ctx, c)
	}
	err := s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
		t := now()
		for _, c := range cs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO hc_sync_log
				(at, book_id, hc_book_id, title, field, direction, old_value, new_value, outcome, message)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				t, c.BookID, c.HCBookID, c.Title, c.Field, c.Direction, c.From, c.To, c.Outcome, c.Message); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM hc_sync_log WHERE id <= (SELECT max(id) FROM hc_sync_log) - ?`, syncLogKeep)
		return err
	})
	if err != nil {
		slog.Warn("Could not save the Hardcover sync history", "code", "HCS-901", "err", err)
	}
}

// logChange writes one sync change to the server log as a sentence.
func logChange(ctx context.Context, c SyncChange) {
	val := func(v string) string {
		if v == "" {
			return "nothing"
		}
		return strconv.Quote(v)
	}
	field := map[string]string{"status": "reading status", "progress": "progress", "rating": "rating",
		"started": "start date", "finished": "finish date", "review": "review", "book": "book"}[c.Field]
	if field == "" {
		field = c.Field
	}
	args := []any{"hcBook", c.HCBookID, "field", c.Field}
	if c.BookID != 0 { // 0: only on Hardcover
		args = append(args, "book", c.BookID)
	}
	switch {
	case c.Outcome == "done" && c.Field == "list" && c.To != "":
		slog.InfoContext(ctx, fmt.Sprintf("Put %q on your Hardcover list %q: %s.", c.Title, c.To, c.Message),
			append(args, "code", "HCS-151")...)
	case c.Outcome == "done" && c.Field == "list":
		slog.InfoContext(ctx, fmt.Sprintf("Took %q off your Hardcover list %q: %s.", c.Title, c.From, c.Message),
			append(args, "code", "HCS-150")...)
	case c.Outcome == "done" && c.Direction == DirTo:
		slog.InfoContext(ctx, fmt.Sprintf("Sent the %s of %q to Hardcover: %s (Hardcover had %s).", field, c.Title, val(c.To), val(c.From)),
			append(args, "code", "HCS-110")...)
	case c.Outcome == "done" && c.Direction == DirFrom:
		slog.InfoContext(ctx, fmt.Sprintf("Took the %s of %q from Hardcover: %s (the library had %s).", field, c.Title, val(c.To), val(c.From)),
			append(args, "code", "HCS-120")...)
	case c.Outcome == "failed":
		slog.WarnContext(ctx, fmt.Sprintf("Could not sync the %s of %q with Hardcover: %s", field, c.Title, c.Message),
			append(args, "code", "HCS-210")...)
	case c.Outcome == "conflict":
		slog.InfoContext(ctx, fmt.Sprintf("The %s of %q differs: the library has %s, Hardcover has %s (%s).", field, c.Title, val(c.To), val(c.From), c.Message),
			append(args, "code", "HCS-140")...)
	default:
		msg := fmt.Sprintf("Left the %s of %q as it is", field, c.Title)
		if c.Message != "" {
			msg += ": " + c.Message
		}
		slog.DebugContext(ctx, msg+".", append(args, "code", "HCS-130", "outcome", c.Outcome)...)
	}
}

// ---- the queue and the loop ----

// queueBooks puts books in the queue, due now.
func (s *Service) queueBooks(ctx context.Context, ids []int64) error {
	return s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
		t := now().Add(-syncDebounce)
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `INSERT INTO hc_sync_queue (book_id, queued_at, next_at)
				SELECT id, ?, ? FROM books WHERE id = ? AND hardcover_id IS NOT NULL
				ON CONFLICT (book_id) DO UPDATE SET next_at = min(next_at, excluded.next_at), attempts = 0`, t, t, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) queueAllLinked(ctx context.Context) error {
	t := now().Add(-syncDebounce)
	_, err := s.Store.W.ExecContext(ctx, `INSERT INTO hc_sync_queue (book_id, queued_at, next_at)
		SELECT id, ?, ? FROM books WHERE hardcover_id IS NOT NULL
		ON CONFLICT (book_id) DO UPDATE SET next_at = min(next_at, excluded.next_at)`, t, t)
	return err
}

// PushReading is the hook for writers that changed reading states (Kobo
// sync): the triggers already queued the books; this sends them now.
func (s *Service) PushReading(ctx context.Context, bookIDs []int64) {
	if len(bookIDs) == 0 {
		return
	}
	if err := s.queueBooks(ctx, bookIDs); err != nil {
		slog.Warn("Could not queue Kobo reading progress for Hardcover", "code", "HCS-902", "err", err)
	}
	s.wake()
}

func (s *Service) wake() {
	if s.wakeCh == nil {
		return
	}
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// canSync reports whether pushes and pulls may run now.
func (s *Service) canSync(ctx context.Context) (SyncSettings, bool) {
	st, err := s.SyncSettings(ctx)
	if err != nil || !st.Enabled || !s.Client.HasToken() || s.state(ctx).TokenRejected || !s.cacheReady(ctx) {
		return st, false
	}
	return st, true
}

// syncLoop drains the queue according to the push timing.
func (s *Service) syncLoop(ctx context.Context) {
	t := time.NewTicker(syncTick)
	defer t.Stop()
	var lastBatch time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wakeCh:
		}
		lastBatch = s.syncRound(ctx, now(), lastBatch)
	}
}

// syncRound is one turn of the loop at the time at: it sends what the push
// timing lets out now, and returns when the last batch went out.
func (s *Service) syncRound(ctx context.Context, at, lastBatch time.Time) time.Time {
	s.sendUpNext(ctx) // by hand: whatever the rules and the push timing
	st, ok := s.canSync(ctx)
	if !ok {
		return lastBatch
	}
	switch st.Push {
	case "instant":
		s.drain(ctx, st, at.Add(-syncDebounce), nil)
	case "batched":
		if at.Sub(lastBatch) >= time.Duration(st.BatchMinutes)*time.Minute {
			s.drain(ctx, st, at, nil)
			return at
		}
	}
	return lastBatch
}

// drain compares and pushes queued books that are due (queued before
// settledBefore). Failed books are retried later with backoff; an account
// problem (token, daily limit) stops the round.
func (s *Service) drain(ctx context.Context, st SyncSettings, settledBefore time.Time, progress func(done, total int)) (done, failed int) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	// One account throughout: every request goes out with the token the
	// round started with, and the round stops at the next book once the
	// token changed. Checked again under syncMu: a round that waited for it
	// may find another account's (or no) fetched shelf by now.
	ctx, fp := s.Client.Pin(ctx)
	if !s.cacheReadyFor(ctx, fp) {
		return
	}
	if !s.drainRemovals(ctx) {
		failed++
		return
	}
	type item struct {
		id int64
		// queuedAt is the stored text, not a time.Time: the link trigger
		// writes SQLite's time text, and a value parsed and formatted again
		// by Go no longer compares equal to it.
		queuedAt string
		attempts int
	}
	for round := 0; round < 1000; round++ {
		rows, err := s.Store.R.QueryContext(ctx, `SELECT book_id, CAST(queued_at AS TEXT), attempts FROM hc_sync_queue
			WHERE next_at <= ? AND queued_at <= ? ORDER BY next_at, book_id LIMIT 50`, now(), settledBefore)
		if err != nil {
			slog.Warn("Could not read the Hardcover sync queue", "code", "HCS-903", "err", err)
			return
		}
		var items []item
		for rows.Next() {
			var it item
			if err := rows.Scan(&it.id, &it.queuedAt, &it.attempts); err == nil {
				items = append(items, it)
			}
		}
		rows.Close()
		if len(items) == 0 {
			s.leaveUpNext(ctx, st)
			return
		}
		for _, it := range items {
			if ctx.Err() != nil || s.Client.TokenFingerprint() != fp {
				return
			}
			pending, err := s.syncBook(ctx, it.id, st, true)
			switch {
			case err == nil && !pending:
				done++
				// Unless it changed again meanwhile (a later queued_at).
				_, _ = s.Store.W.ExecContext(ctx, `DELETE FROM hc_sync_queue WHERE book_id = ? AND queued_at <= ?`, it.id, it.queuedAt)
			case isAccountError(err):
				s.failState(ctx, err)
				return
			default:
				failed++
				msg := "push pending"
				if err != nil {
					msg = err.Error()
					slog.Warn("Could not sync a book with Hardcover; it will be tried again later", "code", "HCS-220", "book", it.id, "err", err)
				}
				_, _ = s.Store.W.ExecContext(ctx, `UPDATE hc_sync_queue SET attempts = attempts + 1, next_at = ?, last_error = ?
					WHERE book_id = ?`, now().Add(backoff(it.attempts+1)), msg, it.id)
			}
			if progress != nil {
				progress(done+failed, 0)
			}
		}
		s.publish(Event{What: "sync"})
	}
	return
}

func isAccountError(err error) bool {
	return errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrDailyQuota) || errors.Is(err, ErrNoToken) ||
		errors.Is(err, context.Canceled)
}

// backoff after the n-th failed attempt: 1 min, 5 min, 30 min, 2 h, then 6 h.
func backoff(n int) time.Duration {
	steps := []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour}
	if n-1 < len(steps) && n >= 1 {
		return steps[n-1]
	}
	return 6 * time.Hour
}

// syncAfterRefresh compares the books whose Hardcover entries changed (all
// linked books after a full refresh). Pulls happen in every push mode;
// pushes only in instant mode: otherwise they stay in the queue for the next
// batch or "Sync now".
func (s *Service) syncAfterRefresh(ctx context.Context, full bool, hcIDs []int64) {
	st, ok := s.canSync(ctx)
	if !ok {
		return
	}
	var ids []int64
	if full {
		rows, err := s.Store.R.QueryContext(ctx, `SELECT id FROM books WHERE hardcover_id IS NOT NULL`)
		if err != nil {
			return
		}
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
	} else if len(hcIDs) > 0 {
		nids := make([]sql.NullInt64, len(hcIDs))
		for i, id := range hcIDs {
			nids[i] = sql.NullInt64{Int64: id, Valid: true}
		}
		rows, err := s.Store.RQ.LibraryBooksForHCIDs(ctx, nids)
		if err != nil {
			return
		}
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	s.syncMu.Lock()
	allowPush := st.Push == "instant"
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		start := now()
		pending, err := s.syncBook(ctx, id, st, allowPush)
		if isAccountError(err) {
			s.syncMu.Unlock()
			s.failState(ctx, err)
			return
		}
		if err != nil || pending {
			// Leave it to the queue (retry or a later push).
			_ = s.queueBooks(ctx, []int64{id})
			continue
		}
		_, _ = s.Store.W.ExecContext(ctx, `DELETE FROM hc_sync_queue WHERE book_id = ? AND queued_at <= ? AND attempts = 0`, id, start)
	}
	s.syncMu.Unlock()
	s.publish(Event{What: "sync"})
}

// ---- "Sync now" ----

// EnqueueSync starts a job that compares every linked book and sends all
// pending pushes, whatever the push timing.
func (s *Service) EnqueueSync(ctx context.Context) (dbq.Job, error) {
	if !s.Client.HasToken() {
		return dbq.Job{}, ErrNoToken
	}
	st, err := s.SyncSettings(ctx)
	if err != nil {
		return dbq.Job{}, err
	}
	if !st.Enabled {
		return dbq.Job{}, ErrSyncOff
	}
	if j, ok := s.activeJob(ctx, KindSync, nil); ok {
		return j, nil
	}
	return s.Jobs.Enqueue(ctx, KindSync, "Sync with Hardcover", struct{}{})
}

func (s *Service) runSync(ctx context.Context, r *jobs.Run) (any, error) {
	st, err := s.SyncSettings(ctx)
	if err != nil {
		return nil, err
	}
	if !st.Enabled {
		return nil, ErrSyncOff
	}
	if !s.cacheReady(ctx) {
		// A new token's account: its shelf is not fetched yet (account.go).
		return nil, ErrAccountPending
	}
	if err := s.queueAllLinked(ctx); err != nil {
		return nil, err
	}
	var total int
	_ = s.Store.R.QueryRowContext(ctx, `SELECT count(*) FROM hc_sync_queue WHERE next_at <= ?`, now()).Scan(&total)
	r.Progress(0.02, fmt.Sprintf("Comparing %d books", total))
	done, failed := s.drain(ctx, st, now(), func(n, _ int) {
		r.Progress(0.02+0.97*float64(n)/float64(max(total, 1)), fmt.Sprintf("%d of %d books", n, total))
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if st := s.state(ctx); st.TokenRejected {
		return nil, ErrUnauthorized
	}
	msg := fmt.Sprintf("%d books compared", done)
	if failed > 0 {
		msg += fmt.Sprintf(", %d will be retried", failed)
	}
	r.Progress(1, msg)
	return map[string]int{"compared": done, "failed": failed}, nil
}

// ---- reading the state (API) ----

// SyncStatusView is the sync's state for the settings page.
type SyncStatusView struct {
	Settings      SyncSettings
	Queued        int // books waiting to be compared or pushed
	Retrying      int // of those, after a failure
	LastError     string
	Conflicts     int
	Linked        int // library books linked to Hardcover
	HardcoverOnly int // on Hardcover shelves, not in the library
	LibraryOnly   int // library books not linked
	RequestsLeft  int // today's Hardcover requests left (-1 unknown)
}

func (s *Service) SyncStatus(ctx context.Context) (SyncStatusView, error) {
	st, err := s.SyncSettings(ctx)
	if err != nil {
		return SyncStatusView{}, err
	}
	v := SyncStatusView{Settings: st, RequestsLeft: -1}
	var lastErr sql.NullString
	err = s.Store.R.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM hc_sync_queue)+(SELECT count(*) FROM hc_removals),
		(SELECT count(*) FROM hc_sync_queue WHERE attempts > 0)+(SELECT count(*) FROM hc_removals WHERE attempts>0),
		(SELECT last_error FROM (SELECT last_error,next_at FROM hc_sync_queue WHERE attempts > 0 UNION ALL SELECT last_error,next_at FROM hc_removals WHERE attempts>0) ORDER BY next_at DESC LIMIT 1),
		(SELECT count(DISTINCT book_id) FROM hc_sync_conflicts),
		(SELECT count(*) FROM books WHERE hardcover_id IS NOT NULL),
		(SELECT count(*) FROM hc_user_books ub WHERE ub.status <> 'ignored' AND NOT EXISTS (SELECT 1 FROM hc_removals d WHERE d.hc_book_id=ub.hc_book_id)
			AND NOT EXISTS (SELECT 1 FROM books b WHERE b.hardcover_id = ub.hc_book_id)),
		(SELECT count(*) FROM books WHERE hardcover_id IS NULL)`).Scan(
		&v.Queued, &v.Retrying, &lastErr, &v.Conflicts, &v.Linked, &v.HardcoverOnly, &v.LibraryOnly)
	v.LastError = lastErr.String
	if q := s.Client.Quota(); q.Known {
		v.RequestsLeft = q.DailyRemaining
	}
	return v, err
}

// SyncLog returns log entries, newest first, older than beforeID (0: from
// the newest).
func (s *Service) SyncLog(ctx context.Context, beforeID int64, limit int) ([]SyncLogEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if beforeID <= 0 {
		beforeID = math.MaxInt64
	}
	rows, err := s.Store.R.QueryContext(ctx, `SELECT id, at, coalesce(book_id, 0), coalesce(hc_book_id, 0), title, field,
		direction, coalesce(old_value, ''), coalesce(new_value, ''), outcome, message
		FROM hc_sync_log WHERE id < ? ORDER BY id DESC LIMIT ?`, beforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyncLogEntry{}
	for rows.Next() {
		var e SyncLogEntry
		if err := rows.Scan(&e.ID, &e.At, &e.BookID, &e.HCBookID, &e.Title, &e.Field, &e.Direction,
			&e.From, &e.To, &e.Outcome, &e.Message); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

type SyncLogEntry struct {
	ID int64
	At time.Time
	SyncChange
}

// SyncPreview compares every linked book under the current (or given)
// rules and returns what would happen, changing nothing and asking
// Hardcover nothing. It reads everything in a fixed number of queries,
// whatever the library's size (PERF-01).
func (s *Service) SyncPreview(ctx context.Context, st *SyncSettings) ([]SyncChange, error) {
	if st == nil {
		cur, err := s.SyncSettings(ctx)
		if err != nil {
			return nil, err
		}
		st = &cur
	}
	rows, err := s.loadRows(ctx, 0)
	if err != nil {
		return nil, err
	}
	var pv previewInputs
	if pv.seedNow, err = s.seedsDue(ctx, 0, *st, false); err != nil {
		return nil, err
	}
	if pv.seedAfterPull, err = s.seedsDue(ctx, 0, *st, true); err != nil {
		return nil, err
	}
	if pv.reviews, err = s.reviewsWaiting(ctx, 0, *st); err != nil {
		return nil, err
	}
	out := []SyncChange{}
	for _, r := range rows {
		if err := ctx.Err(); err != nil { // the page asked again or went away
			return nil, err
		}
		out = append(out, previewBook(r, *st, pv)...)
	}
	// Last, as in a sync: started books leave the Up next lists (upnext.go).
	es, err := s.upNextLeavers(ctx, *st, pulledStatuses(out))
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		out = append(out, e.change("planned"))
	}
	return out, nil
}

// previewInputs is what the preview reads besides the rows, by book: the
// progress seeds (seed.go) now and after a status pull, and the waiting
// reviews (ownreview.go).
type previewInputs struct {
	seedNow, seedAfterPull map[int64]float64
	reviews                map[int64]waitingReview
}

// previewBook lists what syncBook would do for one book: the field plan, the
// progress seed (seed.go) before it or after a status pull, and the waiting
// review (ownreview.go) after it.
func previewBook(r syncRow, st SyncSettings, pv previewInputs) []SyncChange {
	seedChange := func(p float64) SyncChange {
		return SyncChange{BookID: r.BookID, HCBookID: r.HCBookID, Title: r.Title, Field: "progress", Direction: DirFrom,
			To: pctStr(sql.NullFloat64{Float64: p, Valid: true}), Outcome: "planned", Message: "taken over once, as a start for the Kobo"}
	}
	var out []SyncChange
	if seed, ok := pv.seedNow[r.BookID]; ok {
		out = append(out, seedChange(seed))
		r.Local["progress"] = pctStr(sql.NullFloat64{Float64: seed, Valid: true}) // the plan is made after the seed
	}
	changes := plan(r, st).Changes
	pullsReading := slices.ContainsFunc(changes, func(c SyncChange) bool {
		return c.Field == "status" && c.Direction == DirFrom && c.Outcome == "planned" && c.To == "reading"
	})
	if pullsReading {
		if seed, ok := pv.seedAfterPull[r.BookID]; ok {
			// The sync compares again after the seed: progress agrees then.
			changes = slices.DeleteFunc(changes, func(c SyncChange) bool { return c.Field == "progress" })
			changes = append(changes, seedChange(seed))
		}
	}
	out = append(out, changes...)

	w, ok := pv.reviews[r.BookID]
	// The review needs an entry on the shelves: one that is there, or the
	// one the pushes before it add.
	if ok && (w.ubID != 0 || syncPlan{Changes: changes}.has(DirTo, "planned")) {
		c := w.change(r.BookID, w.there, "planned")
		c.Message = "your review waits to be sent"
		if w.clashes(w.there, w.thereSpoilers) {
			c.Direction, c.Outcome, c.Message = "none", "conflict", "changed on Hardcover; you will be asked"
		}
		out = append(out, c)
	}
	return out
}

// OneSidedBook is a book on only one side.
type OneSidedBook struct {
	BookID   int64 // library book (0 for Hardcover-only)
	HCBookID int64 // Hardcover book (0 for library-only)
	Title    string
	Authors  string
	Status   string // reading status on that side
	Match    string // library-only: matching state (none, rejected, review, pending)
}

// OneSided lists books on Hardcover shelves that are not in the library,
// and library books not linked to Hardcover (each side only if its rule is
// "list").
func (s *Service) OneSided(ctx context.Context, limit int) (hc, lib []OneSidedBook, err error) {
	st, err := s.SyncSettings(ctx)
	if err != nil {
		return nil, nil, err
	}
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	hc, lib = []OneSidedBook{}, []OneSidedBook{}
	if st.HardcoverOnly == "list" {
		rows, err := s.Store.R.QueryContext(ctx, `SELECT ub.hc_book_id, coalesce(hb.title, ''), coalesce(hb.authors, '[]'), ub.status
			FROM hc_user_books ub LEFT JOIN hc_books hb ON hb.id = ub.hc_book_id
			WHERE ub.status <> 'ignored' AND NOT EXISTS (SELECT 1 FROM hc_removals d WHERE d.hc_book_id=ub.hc_book_id) AND NOT EXISTS (SELECT 1 FROM books b WHERE b.hardcover_id = ub.hc_book_id)
			ORDER BY ub.remote_updated_at DESC LIMIT ?`, limit)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var b OneSidedBook
			var authors string
			if err := rows.Scan(&b.HCBookID, &b.Title, &authors, &b.Status); err != nil {
				rows.Close()
				return nil, nil, err
			}
			var as []string
			_ = jsonUnmarshal(authors, &as)
			b.Authors = strings.Join(as, ", ")
			hc = append(hc, b)
		}
		rows.Close()
	}
	if st.LibraryOnly == "list" {
		rows, err := s.Store.R.QueryContext(ctx, `SELECT b.id, b.title,
				coalesce((SELECT group_concat(a.name, ', ') FROM book_authors ba JOIN authors a ON a.id = ba.author_id
					WHERE ba.book_id = b.id), ''),
				coalesce(rs.status, 'want'), coalesce(m.state, 'pending')
			FROM books b LEFT JOIN reading_states rs ON rs.book_id = b.id LEFT JOIN hc_matches m ON m.book_id = b.id
			WHERE b.hardcover_id IS NULL ORDER BY b.sort_title LIMIT ?`, limit)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var b OneSidedBook
			if err := rows.Scan(&b.BookID, &b.Title, &b.Authors, &b.Status, &b.Match); err != nil {
				rows.Close()
				return nil, nil, err
			}
			lib = append(lib, b)
		}
		rows.Close()
	}
	return hc, lib, nil
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }

// SyncConflict is a field waiting for the user's decision.
type SyncConflict struct {
	BookID         int64
	Title          string
	Field          string
	LibraryValue   string
	HardcoverValue string
	DetectedAt     time.Time
}

// Conflicts lists open conflicts, oldest first.
func (s *Service) Conflicts(ctx context.Context) ([]SyncConflict, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT c.book_id, b.title, c.field, coalesce(c.library_value, ''),
		coalesce(c.hardcover_value, ''), c.detected_at
		FROM hc_sync_conflicts c JOIN books b ON b.id = c.book_id ORDER BY c.detected_at, c.book_id, c.field`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyncConflict{}
	for rows.Next() {
		var c SyncConflict
		if err := rows.Scan(&c.BookID, &c.Title, &c.Field, &c.LibraryValue, &c.HardcoverValue, &c.DetectedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
