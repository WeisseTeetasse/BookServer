package kobo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"bookserver/internal/review"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// koboReadings loads the reading state last reported, by book id. (A row
// without a status only counts the web reader's minutes of a look.)
func (s *Service) koboReadings(ctx context.Context) (map[int64]*koboReading, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT book_id, status, progress_percent, content_percent, location,
		spent_minutes, remaining_minutes, COALESCE(times_started, 0), last_modified, COALESCE(device_id, 0), COALESCE(source_key, device_id, 0),
		(SELECT progress_seed FROM reading_states rs WHERE rs.book_id = kobo_reading.book_id) FROM kobo_reading WHERE status <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]*koboReading{}
	for rows.Next() {
		var id int64
		r, err := scanReading(rows, &id)
		if err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rows.Err()
}

// rowQuerier is a database or a transaction: applyReading reads inside its
// write transaction, so that what it decides on cannot change before it writes.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func koboReadingOf(ctx context.Context, q rowQuerier, bookID int64) (*koboReading, error) {
	var id int64
	r, err := scanReading(q.QueryRowContext(ctx, `SELECT book_id, status, progress_percent, content_percent, location,
		spent_minutes, remaining_minutes, COALESCE(times_started, 0), last_modified, COALESCE(device_id, 0), COALESCE(source_key, device_id, 0),
		(SELECT progress_seed FROM reading_states rs WHERE rs.book_id = kobo_reading.book_id) FROM kobo_reading WHERE book_id = ? AND status <> ''`, bookID), &id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

func scanReading(sc interface{ Scan(...any) error }, id *int64) (*koboReading, error) {
	r := &koboReading{}
	var pp, cp sql.NullFloat64
	var loc sql.NullString
	var spent, remain sql.NullInt64
	if err := sc.Scan(id, &r.Status, &pp, &cp, &loc, &spent, &remain, &r.TimesStarted, &r.LastModified, &r.Device, &r.Source, &r.Seed); err != nil {
		return nil, err
	}
	if pp.Valid {
		r.ProgressPercent = &pp.Float64
	}
	if cp.Valid {
		r.ContentPercent = &cp.Float64
	}
	if loc.Valid {
		r.Location = json.RawMessage(loc.String)
	}
	if spent.Valid {
		r.SpentMinutes = &spent.Int64
	}
	if remain.Valid {
		r.RemainMinutes = &remain.Int64
	}
	return r, nil
}

// currentReading is the state to show a Kobo that asks for it.
func (s *Service) currentReading(ctx context.Context, dev Device, b *store.BookMeta) (koboReading, error) {
	kr, err := koboReadingOf(ctx, s.Store.R, b.ID)
	if err != nil {
		return koboReading{}, err
	}
	ps, err := placesOf(ctx, s.Store.R, b.ID)
	if err != nil {
		return koboReading{}, err
	}
	kr = ps.reading(kr, b.Reading)
	if kr != nil && kr.Status == "Reading" && b.Reading.Status != "reading" {
		// The library calls it a look, but the Kobo has the book open: it
		// keeps its place.
		ahead, err := deviceAhead(ctx, s.Store.R, dev.ID, b.UUID)
		if err != nil {
			return koboReading{}, err
		}
		if ahead {
			return *kr, nil
		}
	}
	return ps.newerFor(dev, s.withPlace(b, seedReading(b, kr))), nil
}

// progressSeed is the progress taken over from Hardcover that still guards
// the book against lower Kobo reports (NULL: none).
func progressSeed(ctx context.Context, q rowQuerier, bookID int64) (sql.NullFloat64, error) {
	var seed sql.NullFloat64
	err := q.QueryRowContext(ctx, "SELECT progress_seed FROM reading_states WHERE book_id = ?", bookID).Scan(&seed)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return seed, err
}

// behindSeed reports whether a Kobo's position (percent) is behind the
// progress taken over from Hardcover. Such a position neither winds the
// library back (applyReading) nor goes out to Kobos (seedReading).
func behindSeed(percent float64, seed sql.NullFloat64) bool {
	return seed.Valid && min(max(percent/100, 0), 1) < seed.Float64
}

// koboBehindSeed reports whether a stored Kobo state is behind the seed. One
// without ProgressPercent counts as behind: it cannot show it passed the seed
// (ContentPercent is the place in the chapter, not in the book).
func koboBehindSeed(kr *koboReading) bool {
	return kr != nil && kr.Seed.Valid && (kr.ProgressPercent == nil || behindSeed(*kr.ProgressPercent, kr.Seed))
}

// deviceStatus is the status the Kobo last had for the book: what it reported
// or was sent ("": not known). A Finished on the way counts as sent: the Kobo
// may report it back before its next sync confirms it. For a book still on
// the way it is the status the book was sent with.
func deviceStatus(ctx context.Context, q rowQuerier, deviceID int64, bookUUID string) (string, error) {
	var st string
	err := q.QueryRowContext(ctx, `SELECT COALESCE(kobo_status, '') FROM (
			SELECT kobo_status, CASE op WHEN 'status' THEN 0 ELSE 2 END AS rank, receipt FROM kobo_sync_pending
			WHERE device_id = ?1 AND kind = 'book' AND item = ?2 AND op IN ('put', 'status')
			UNION ALL SELECT kobo_status, 1, 0 FROM kobo_device_books WHERE device_id = ?1 AND book_uuid = ?2
		) ORDER BY rank, receipt DESC LIMIT 1`, deviceID, bookUUID).Scan(&st)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return st, err
}

// placeOnTheWay reports whether the web reader's place is on the way to the
// Kobo, which makes the book one that is being read there.
func placeOnTheWay(ctx context.Context, q rowQuerier, deviceID int64, bookUUID string) (bool, error) {
	var is bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM kobo_sync_pending
		WHERE device_id = ? AND kind = 'book' AND item = ? AND op = 'place' AND kobo_status = 'Reading')`, deviceID, bookUUID).Scan(&is)
	return is, err
}

// deviceAhead reports whether the book was opened on the Kobo since it got its
// status in the library (aheadSQL), going by the same row as deviceStatus.
func deviceAhead(ctx context.Context, q rowQuerier, deviceID int64, bookUUID string) (bool, error) {
	var ahead bool
	err := q.QueryRowContext(ctx, `SELECT `+fmt.Sprintf(aheadSQL, "?2")+` FROM (
			SELECT kobo_status, opened_at, CASE op WHEN 'status' THEN 0 ELSE 2 END AS rank, receipt FROM kobo_sync_pending
			WHERE device_id = ?1 AND kind = 'book' AND item = ?2 AND op IN ('put', 'status')
			UNION ALL SELECT kobo_status, opened_at, 1, 0 FROM kobo_device_books WHERE device_id = ?1 AND book_uuid = ?2
		) db ORDER BY rank, receipt DESC LIMIT 1`, deviceID, bookUUID).Scan(&ahead)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return ahead, err
}

// readingUpdate is one entry of a Kobo's PUT .../state.
type readingUpdate struct {
	EntitlementID   string           `json:"EntitlementId"`
	LastModified    string           `json:"LastModified"`
	CurrentBookmark *currentBookmark `json:"CurrentBookmark"`
	Statistics      *statistics      `json:"Statistics"`
	StatusInfo      *statusInfo      `json:"StatusInfo"`
}

type currentBookmark struct {
	LastModified                 string          `json:"LastModified"`
	ProgressPercent              *float64        `json:"ProgressPercent"`
	ContentSourceProgressPercent *float64        `json:"ContentSourceProgressPercent"`
	Location                     json.RawMessage `json:"Location"`
}

type statistics struct {
	LastModified         string `json:"LastModified"`
	SpentReadingMinutes  *int64 `json:"SpentReadingMinutes"`
	RemainingTimeMinutes *int64 `json:"RemainingTimeMinutes"`
}

type statusInfo struct {
	LastModified        string `json:"LastModified"`
	Status              string `json:"Status"`
	TimesStartedReading *int64 `json:"TimesStartedReading"`
}

// clockSlack is how far ahead of the server a Kobo's clock may be before
// its times are not believed.
const clockSlack = 10 * time.Minute

// readingApplied is what applyReadingTx did to the library.
type readingApplied struct {
	update     store.ReadingUpdate // nil fields: unchanged
	asks       int64               // new review item (stars, or whether it is a reread), 0: none
	koboStatus string
	stats      bool // reading time, time left or pages read changed
	place      bool // where to read on changed, or whether to ask about it
}

// changed reports whether the library's status or progress changed: that goes
// on to Hardcover. A change in the statistics alone (stats) is only shown.
func (a readingApplied) changed() bool { return a.update.Status != nil || a.update.Progress != nil }

// session says whether a report starts another reading of the book.
type session int

const (
	sameSession session = iota
	newSession
	// maybeNew: the Kobo is Reading, and a Finished went out to it before. If
	// it got that, it opened the book again; if that answer was lost, it just
	// reads on, and the Finished is sent again. Its next sync tells
	// (receipts.go). For the library it is a look either way.
	maybeNew
)

// sessionOf works out which it is. Another reading starts when the Kobo goes
// to Reading from Finished or unread: what it reported last, or a Finished it
// was sent because the book was read elsewhere. It also starts when the Kobo
// has started the book more often than it last said (it was finished or marked
// unread in between, and no report said so). at is the time of the report.
func sessionOf(ctx context.Context, q rowQuerier, deviceID int64, bookUUID string, prev *koboReading, u readingUpdate, at time.Time) (session, error) {
	if u.StatusInfo == nil || u.StatusInfo.Status != "Reading" {
		return sameSession, nil
	}
	if prev != nil {
		started := u.StatusInfo.TimesStartedReading
		if prev.Status != "Reading" || started != nil && prev.TimesStarted > 0 && *started > prev.TimesStarted { // 0: never told
			return newSession, nil
		}
	}
	last, err := deviceStatus(ctx, q, deviceID, bookUUID)
	if err != nil || last != "Finished" {
		return sameSession, err
	}
	var sent time.Time
	err = q.QueryRowContext(ctx, `SELECT sent_at FROM kobo_sync_pending
		WHERE device_id = ? AND kind = 'book' AND item = ? AND op = 'status' ORDER BY receipt DESC LIMIT 1`, deviceID, bookUUID).Scan(&sent)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return newSession, nil // it has the Finished
	case err != nil:
		return sameSession, err
	case at.After(sent):
		return maybeNew, nil
	}
	return sameSession, nil // read before the Finished went out
}

// sameValue compares two optional numbers.
func sameValue[T comparable](a, b *T) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// applyReading stores what a Kobo reported for a book and carries it into
// the library's reading status. It returns what that changed.
//
// Everything it decides on is read inside its write transaction (BS-29): two
// Kobos reporting at once are applied one after the other, each against what
// the other wrote, so the older report cannot slip past the time check. The
// library's reading state is read there too, not taken from b (BS-28): a
// request with several entries for the book sees what the earlier ones did.
func (s *Service) applyReading(ctx context.Context, dev Device, b *store.BookMeta, u readingUpdate) (readingApplied, error) {
	return s.applyReport(ctx, dev.source(), b, func(context.Context, *sql.Tx) (readingReport, error) {
		r := readingReport{readingUpdate: u}
		if cb := u.CurrentBookmark; cb != nil {
			r.place = placeOf(dev.ID, cb.Location, cb.ProgressPercent)
		}
		return r, nil
	})
}

// readingReport is what a source says about a book: a Kobo's own words, or the web
// reader's put into them.
type readingReport struct {
	readingUpdate
	place *bookPlace // where it is; nil: it does not say
	still bool       // the web reader: that is where this window was before
	since time.Time  // the web reader: when this window began to read
}

// applyReport applies the report read (made inside the write transaction)
// and follows it up.
func (s *Service) applyReport(ctx context.Context, src source, b *store.BookMeta, read func(ctx context.Context, tx *sql.Tx) (readingReport, error)) (readingApplied, error) {
	var res readingApplied
	st, err := s.Settings(ctx)
	if err != nil {
		return res, err
	}
	// All or nothing: if the library's part failed after the Kobo's Finished was
	// stored, the Kobo's next try would look like a repeat and change nothing.
	err = s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		u, err := read(ctx, tx)
		if err != nil {
			return err
		}
		res, err = s.applyReadingTx(ctx, q, tx, src, b, u, st)
		return err
	})
	if err != nil {
		return readingApplied{}, err
	}
	if s.Review != nil && res.asks != 0 {
		s.Review.Added(res.asks)
	}
	if res.place && s.PlaceChanged != nil {
		s.PlaceChanged(b.ID)
	}
	if !res.changed() {
		return res, nil
	}
	s.readingApplied(ctx, src, b.ID, b.Title, res)
	return res, nil
}

// readingApplied follows up a change a Kobo or the web reader made to a book's reading state in
// the library, once it is stored.
func (s *Service) readingApplied(ctx context.Context, src source, bookID int64, title string, res readingApplied) {
	lu := res.update
	if s.Review != nil {
		s.Review.CloseRated(ctx, bookID)
	}
	var what []string
	if lu.Status != nil {
		what = append(what, "now "+map[string]string{"read": "read", "reading": "reading", "want": "want to read"}[*lu.Status])
	}
	if lu.Progress != nil {
		what = append(what, fmt.Sprintf("at %.0f%%", *lu.Progress*100))
	}
	slog.Info(fmt.Sprintf("Reading %s: %q is %s.", src.on(), title, strings.Join(what, ", ")),
		"code", "KOB-150", "device", src.Key, "book", bookID, "koboStatus", res.koboStatus)
}

// libraryReading is the book's status, progress and dates in
// reading_states, as the transaction sees them ("want" when it has no row).
func libraryReading(ctx context.Context, q rowQuerier, bookID int64) (store.Reading, error) {
	r := store.Reading{Status: "want"}
	err := q.QueryRowContext(ctx, "SELECT status, progress, started_at, finished_at FROM reading_states WHERE book_id = ?", bookID).
		Scan(&r.Status, &r.Progress, &r.StartedAt, &r.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return r, err
}

// sentSince is when the book was sent to the Kobo, but no earlier than from;
// zero: not on record.
func sentSince(ctx context.Context, q rowQuerier, deviceID int64, bookUUID string, from time.Time) (time.Time, error) {
	var sent time.Time
	err := q.QueryRowContext(ctx, `SELECT synced_at FROM kobo_device_books WHERE device_id = ? AND book_uuid = ?`, deviceID, bookUUID).Scan(&sent)
	if errors.Is(err, sql.ErrNoRows) { // no sync has confirmed it yet
		err = q.QueryRowContext(ctx, `SELECT sent_at FROM kobo_sync_pending
			WHERE device_id = ? AND kind = 'book' AND item = ? AND op = 'put' ORDER BY receipt LIMIT 1`, deviceID, bookUUID).Scan(&sent)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err == nil && sent.Before(from) {
		sent = from
	}
	return sent, err
}

// minutesSince is the reading time a Kobo's report adds. total is that Kobo's
// own running total for the book, so it is compared with the last one from the
// same Kobo, never another's (BS-30). A lower total (the book was reset on
// that Kobo) is the new start.
//
// The first total counts when it can have been read that day since the Kobo
// was added: a Kobo reports a new book only after the first minutes in it (9
// of them on a Libra 2). Shortly after midnight the day before is taken in, as
// far back as the book is known to have been on the Kobo. A longer one belongs
// to no one day; it comes back as undated and is not counted. The web reader's
// total starts here with nothing.
//
// stale: the source has said something later already. Its totals only grow, so
// a lower one is then an old one, not a new start.
func minutesSince(ctx context.Context, tx *sql.Tx, bookID int64, bookUUID string, src source, total int64, at time.Time, stale bool) (step, undated int64, err error) {
	var last int64
	err = tx.QueryRowContext(ctx, "SELECT spent_minutes FROM kobo_device_minutes WHERE book_id = ? AND device_key = ?",
		bookID, src.Key).Scan(&last)
	switch {
	case errors.Is(err, sql.ErrNoRows) && src.web():
		step = max(total, 0)
	case errors.Is(err, sql.ErrNoRows):
		l := at.In(time.Local)
		since := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.Local)
		sent, serr := sentSince(ctx, tx, src.Key, bookUUID, at.Add(-24*time.Hour))
		if serr != nil {
			return 0, 0, serr
		}
		if !sent.IsZero() && sent.Before(since) {
			since = sent
		}
		if src.Since.After(since) {
			since = src.Since
		}
		if time.Duration(total)*time.Minute <= at.Sub(since)+clockSlack {
			step = max(total, 0)
		} else {
			undated = total
		}
	case err != nil:
		return 0, 0, err
	case stale && total <= last:
		return 0, 0, nil
	default:
		step = max(total-last, 0)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO kobo_device_minutes (book_id, device_key, spent_minutes) VALUES (?, ?, ?)
		ON CONFLICT (book_id, device_key) DO UPDATE SET spent_minutes = excluded.spent_minutes`, bookID, src.Key, total)
	return step, undated, err
}

// applyReadingTx is the one set of rules for what is reported about a book, by
// a Kobo or by the web reader.
func (s *Service) applyReadingTx(ctx context.Context, q *dbq.Queries, tx *sql.Tx, src source, b *store.BookMeta, u readingReport, marks Settings) (readingApplied, error) {
	var none readingApplied
	stored, err := koboReadingOf(ctx, tx, b.ID)
	if err != nil {
		return none, err
	}
	lib, err := libraryReading(ctx, tx, b.ID)
	if err != nil {
		return none, err
	}
	ps, err := placesOf(ctx, tx, b.ID)
	if err != nil {
		return none, err
	}
	prev := ps.reading(stored, lib)
	if prev != stored { // the place of a look in the web reader is the book's now
		if err := adopt(ctx, tx, b.ID, prev); err != nil {
			return none, err
		}
	}
	now := time.Now().UTC()
	reported := u.StatusInfo != nil && u.StatusInfo.Status != ""
	r := koboReading{Status: "ReadyToRead", LastModified: now}
	if prev != nil {
		r = *prev
	} else if !reported {
		// The first word about the book says nothing about its status: it is
		// the one this Kobo has. (A status it does report is compared with
		// "ReadyToRead": a Kobo that did not take the status it was sent must
		// not turn a book being read, or read, into an unread one.)
		st, err := deviceStatus(ctx, tx, src.Key, b.UUID)
		if err != nil {
			return none, err
		}
		if st != "" {
			r.Status = st
		}
	}
	says := r.Status // the status the source gives the book
	if reported {
		says = u.StatusInfo.Status
	}
	lm := now
	if t, ok := parseTS(u.LastModified); ok {
		lm = t
	}
	// A Kobo whose clock runs ahead would otherwise lock the book: every
	// later report looks older than the one it sent. Times in the future
	// count as now, and a stored one in the future no longer blocks.
	if lm.After(now.Add(clockSlack)) {
		slog.Warn(fmt.Sprintf("%s reported reading %q at %s, which is in the future; its clock may be wrong. Using the server's time.",
			src, b.Title, lm.Format(time.RFC3339)), "code", "KOB-232", "device", src.Key, "book", b.ID)
		lm = now.Truncate(time.Second) // Kobo times have whole seconds; the next report must not look older
	}
	own := ps[src.Key]
	// stale: the source itself said something later already.
	// The web reader has windows on several devices: of one only its place can
	// be older than another's.
	stale := own != nil && lm.Before(own.Reported) && !own.Reported.After(now.Add(clockSlack))
	if src.web() {
		stale = own != nil && lm.Before(own.At)
	}
	// late: somebody said something later, so this report (say from a Kobo that
	// was offline) changes the status only if it finished the book. Whether its
	// place is older is another matter: the later report may have brought none
	// (a Kobo closed with no page turned), and then this one's is the newest.
	inFuture := func(t time.Time) bool { return t.After(now.Add(clockSlack)) }
	late := prev != nil && lm.Before(prev.LastModified) && !inFuture(prev.LastModified)
	var here *bookPlace // the book's place so far
	placeLate := false
	if prev != nil {
		if here = placeOf(prev.Source, prev.Location, prev.ProgressPercent); here != nil {
			here.At = ps.at(prev)
			if p := ps[prev.Source]; p != nil {
				here.Share, here.Reported = p.Share, p.Reported
				if here.File == "" || here.Span == "" {
					here.File, here.Span = p.File, p.Span
				}
			}
			placeLate = lm.Before(here.At) && !inFuture(here.At)
		}
	}
	webHere := prev != nil && prev.Source == webKey && prev.Status == "Reading"
	elsewhere := here != nil && prev.Source != 0 && prev.Source != src.Key
	if !late {
		r.LastModified = lm
	}

	// Another reading of the book starts without the last one's place: the
	// position, the percentages and the time left go before this report's own
	// are taken. Kept, a report without a bookmark would put a reread at the
	// last page and 100 %, here, on Hardcover and on other Kobos. The time
	// spent is the Kobo's running total and stays. (A Kobo that opens a book
	// it had finished while that is being read in the web reader joins in.)
	start := sameSession
	switch {
	case late:
	case src.web():
		if prev != nil && prev.Status != "Reading" {
			start = newSession
		}
	default:
		if start, err = sessionOf(ctx, tx, src.Key, b.UUID, prev, u.readingUpdate, lm); err != nil {
			return none, err
		}
	}
	if start != sameSession && !webHere {
		r.Location, r.ProgressPercent, r.ContentPercent, r.RemainMinutes = nil, nil, nil, nil
	}

	// Moved, or only opened and closed where it was?
	moved := u.place != nil && !u.place.same(own)
	if src.web() {
		moved = u.place != nil && !u.still
	}
	statusChanged := false // against what was last reported for the book
	finishedNow := false   // this source went to Finished with this update
	onDevice := ""         // the status this Kobo had, from its own report or sent to it by a sync
	if reported {
		si := u.StatusInfo
		if onDevice, err = deviceStatus(ctx, tx, src.Key, b.UUID); err != nil {
			return none, err
		}
		statusChanged = !late && si.Status != r.Status
		switch {
		case si.Status != "Finished":
		case src.web():
			finishedNow = moved
		default:
			last := onDevice
			if last == "" && prev != nil && !webHere {
				last = prev.Status
			}
			finishedNow = last != "Finished"
			if !finishedNow && moved {
				// It may have got the book back as Reading, from the web reader.
				if finishedNow, err = placeOnTheWay(ctx, tx, src.Key, b.UUID); err != nil {
					return none, err
				}
			}
		}
	}
	// A Kobo that has the book as finished or unread since before it was read
	// in the web reader, and says so again, changes nothing about that.
	// Nor does one that never had it opened, about what another Kobo said (which
	// may have finished it without a place, so prev.Source does not tell).
	oldNews := !src.web() && (webHere && says == "Finished" && !finishedNow ||
		prev != nil && prev.Status != "ReadyToRead" && says == "ReadyToRead" && onDevice == "ReadyToRead")
	if reported && !late && !oldNews {
		r.Status = says
		if n := u.StatusInfo.TimesStartedReading; n != nil {
			r.TimesStarted = *n
		}
	}

	// Does the report's place become the book's? Not when there is a newer
	// one, nor when the source did not move and another one read on since.
	wins := u.place != nil && !stale && !placeLate && !oldNews && (moved || !elsewhere || finishedNow) &&
		(!late || r.Status == "Reading" && says == "Reading")
	if cb := u.CurrentBookmark; cb != nil && (wins || u.place == nil && !late && !webHere && !oldNews) {
		if src.web() {
			r.Location, r.ContentPercent = nil, nil
		}
		if p := cb.ProgressPercent; p != nil {
			if r.ProgressPercent == nil || *r.ProgressPercent != *p {
				// The Kobo moved: where it was, and the time left from there,
				// go, unless this report says them anew.
				r.Location, r.ContentPercent, r.RemainMinutes = nil, nil, nil
			}
			r.ProgressPercent = p
		}
		if cb.ContentSourceProgressPercent != nil {
			r.ContentPercent = cb.ContentSourceProgressPercent
		}
		if len(cb.Location) > 0 && string(cb.Location) != "null" {
			r.Location = cb.Location
		}
	}
	if wins || r.Source == 0 {
		r.Source = src.Key
	}
	if st := u.Statistics; st != nil && !src.web() {
		// Late, only this Kobo's own total goes on from the one kept.
		if st.SpentReadingMinutes != nil && !stale && (!late || prev.Device == src.Key || prev.SpentMinutes == nil) {
			r.SpentMinutes = st.SpentReadingMinutes
		}
		if st.RemainingTimeMinutes != nil && !late && (wins || u.place == nil && !webHere && !oldNews) {
			r.RemainMinutes = st.RemainingTimeMinutes
		}
	}
	if !src.web() && (!late || r.Device == 0) {
		r.Device = src.Key
	}

	// kobo_reading is what Kobos are told, so a look in the web reader stays
	// out of it: only its minutes are kept there.
	save := func() error {
		if !late {
			return putReading(ctx, tx, b.ID, &r)
		}
		// The pages were read at the report's time (the trigger logs them at
		// last_modified), but the last word about the book is a later one.
		if wins {
			r.LastModified = lm
			if err := putReading(ctx, tx, b.ID, &r); err != nil {
				return err
			}
			r.LastModified = prev.LastModified
		}
		return putReading(ctx, tx, b.ID, &r)
	}
	if src.web() {
		_, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO kobo_reading (book_id, status, last_modified) VALUES (?, '', ?)", b.ID, lm)
	} else {
		err = save()
	}
	if err != nil {
		return none, err
	}
	cur := lib.Status
	var was koboReading
	if prev != nil {
		was = *prev
	}
	// Only a total this report brought: r may carry one kept from another Kobo.
	var minutes, undated int64
	if st := u.Statistics; st != nil && st.SpentReadingMinutes != nil {
		if minutes, undated, err = minutesSince(ctx, tx, b.ID, b.UUID, src, *st.SpentReadingMinutes, lm, stale); err != nil {
			return none, err
		}
		if src.web() {
			if _, err := tx.ExecContext(ctx, "UPDATE kobo_reading SET web_minutes = MAX(web_minutes, ?) WHERE book_id = ?", *st.SpentReadingMinutes, b.ID); err != nil {
				return none, err
			}
		}
	}
	// Reading, or only a look into a book that is not being read here (owner,
	// 2026-12-22)? The last minutes in a book finished that day are reading, and
	// so is what was read before it was finished and only came in now.
	looking := cur != "reading" &&
		!(cur == "read" && lib.FinishedAt.Valid && (says == "Finished" && store.LookDayOf(lib.FinishedAt.Time) == store.LookDayOf(lm) ||
			late && lm.Before(lib.FinishedAt.Time)))
	since, err := statusSince(ctx, tx, b.ID)
	if err != nil {
		return none, err
	}
	var today store.LookDay // the looks of the report's day, this one included
	if looking {
		from := was.ProgressPercent
		switch {
		case src.web() && own != nil && !own.At.Before(since):
			from = own.Percent // its looks are only kept there
		case start != sameSession:
			from = nil
		}
		further := r.ProgressPercent != nil && !sameValue(from, r.ProgressPercent) && (wins || !src.web() && !late)
		if minutes > 0 || further {
			look := store.Look{BookID: b.ID, At: lm, Minutes: minutes}
			if further {
				look.Was, look.Progress = share(from), share(r.ProgressPercent)
			}
			if err := store.HoldLookTx(ctx, tx, look); err != nil {
				return none, err
			}
		}
		days, err := store.LookDays(ctx, tx, b.ID)
		if err != nil {
			return none, err
		}
		for _, d := range days {
			if d.Day == store.LookDayOf(lm) {
				today = d
			}
		}
	} else if minutes > 0 {
		if _, err := tx.ExecContext(ctx, "INSERT INTO reading_log (source, at, book_id, minutes) VALUES ('library', ?, ?, ?)",
			lm, b.ID, minutes); err != nil {
			return none, err
		}
	}

	// Into the library: the Kobo is where reading happens.
	var lu store.ReadingUpdate
	seedPassed := false
	// A late report has no say in a status the person gave the book since. (A
	// book being read may be so only because it was opened again after the Kobo
	// had finished it.)
	settled := late && lm.Before(since) && cur != "reading"
	switch says {
	case "Finished":
		// Only the change to Finished counts. A repeated or merely stored
		// Finished leaves a status set in the library or on Hardcover since
		// then (a reread, DNF) alone (owner, 2026-12-19).
		if finishedNow && cur != "read" && !settled {
			lu.Status, lu.LooksFrom = ptr("read"), &lm
		}
	case "Reading":
		// A book to read is being read from the first day with enough minutes
		// in it. Looks on different days do not add up. (Time the Kobo spent
		// on unknown days is more than a day's worth: that is no look.)
		if cur == "want" && max(today.Minutes, undated) >= marks.ReadingMinutes && !settled {
			lu.Status = ptr("reading")
		}
		if r.ProgressPercent != nil && (cur == "reading" || lu.Status != nil) && (wins || !src.web() && !late) {
			p := *share(r.ProgressPercent)
			seed, err := progressSeed(ctx, tx, b.ID)
			if err != nil {
				return none, err
			}
			if src.web() {
				// It opened at that progress: where it is now was gone to.
				seedPassed, seed = seed.Valid, sql.NullFloat64{}
			}
			switch {
			case behindSeed(*r.ProgressPercent, seed):
				// Progress taken over from Hardcover: a Kobo that opened the
				// book at the start does not wind it back (owner, 2026-12-18).
				slog.Debug(fmt.Sprintf("Kobo %q is at %.0f%% in %q, behind the %.0f%% taken over from Hardcover; the library keeps %.0f%% until the Kobo passes it.",
					src.Name, p*100, b.Title, seed.Float64*100, seed.Float64*100),
					"code", "KOB-151", "device", src.Key, "book", b.ID)
			case !lib.Progress.Valid || lib.Progress.Float64 != p:
				lu.Progress = &p
			}
			if seed.Valid && !behindSeed(*r.ProgressPercent, seed) {
				seedPassed = true
			}
		}
	case "ReadyToRead":
		if statusChanged && !oldNews && (cur == "reading" || cur == "read") {
			lu.Status = ptr("want") // marked unread on the Kobo
		}
	}
	// Start and finish are when it happened on the Kobo, not when it synced.
	at := lm
	if finishedNow || statusChanged || start != sameSession {
		if t, ok := parseTS(u.StatusInfo.LastModified); ok && !t.After(now) {
			at = t
		}
	}
	if lu.Status != nil {
		// The day it was really begun, not the first look into it; but a book
		// opened before midnight and read past it was begun when it was opened.
		overnight := store.LookDayOf(lm.Add(-time.Duration(minutes)*time.Minute)) != store.LookDayOf(lm)
		if today.Minutes > 0 && *lu.Status == "reading" && !(overnight && at.Before(today.Start)) {
			at = today.Start
		}
		if at.After(b.AddedAt) { // a clock that was never set says 1970 or 2000
			switch *lu.Status {
			case "reading":
				lu.StartedAt = &at
			case "read":
				lu.FinishedAt = &at
			}
		}
	}
	if reported && !src.web() && !stale {
		// Set when the Kobo opened the book with this report. Not while a Finished
		// is on the way to it: it may just read on (maybeNew), or have read before
		// that went out.
		var opened *time.Time
		if says == "Reading" && (start == newSession || start == sameSession && onDevice != "Reading" && onDevice != "Finished") {
			opened = &now
			if late {
				opened = &lm
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE kobo_device_books SET kobo_status = ?, opened_at = COALESCE(?, opened_at)
			WHERE device_id = ? AND book_uuid = ?`, says, opened, src.Key, b.UUID); err != nil {
			return none, err
		}
		// It also wins over a status on the way to the Kobo.
		if _, err := tx.ExecContext(ctx, `UPDATE kobo_sync_pending SET kobo_status = ?, opened_at = COALESCE(?, opened_at)
			WHERE device_id = ? AND kind = 'book' AND item = ? AND op IN ('put', 'place')`, says, opened, src.Key, b.UUID); err != nil {
			return none, err
		}
		if start == maybeNew {
			// Kept until the next sync says whether the Finished arrived: as
			// Reading, since the book was opened (receipts.go, confirm).
			if _, err := tx.ExecContext(ctx, `UPDATE kobo_sync_pending SET kobo_status = 'Reading', sent_at = ?, opened_at = ?
				WHERE device_id = ? AND kind = 'book' AND item = ? AND op = 'status'`, at, now, src.Key, b.UUID); err != nil {
				return none, err
			}
		} else if _, err := tx.ExecContext(ctx, `DELETE FROM kobo_sync_pending
			WHERE device_id = ?1 AND kind = 'book' AND item = ?2 AND op = 'status' AND NOT (kobo_status = 'Reading' AND ?3 = 'Reading')`,
			src.Key, b.UUID, says); err != nil {
			return none, err
		}
	}
	res := readingApplied{update: lu, koboStatus: says}
	if res.place, err = s.keepPlaces(ctx, tx, b, ps, src, u, placesNow{lm: lm, now: now, moved: moved, wins: wins, stale: stale,
		here: here, elsewhere: elsewhere, reading: cur == "reading" && lu.Status == nil || lu.Status != nil && *lu.Status == "reading",
		over: start != sameSession || lu.Status != nil && *lu.Status == "read"}); err != nil {
		return none, err
	}
	if src.web() && (cur == "reading" || lu.Status != nil) {
		if err := save(); err != nil {
			return none, err
		}
	}
	if seedPassed {
		if _, err := tx.ExecContext(ctx, "UPDATE reading_states SET progress_seed = NULL WHERE book_id = ?", b.ID); err != nil {
			return none, err
		}
	}
	// What the pages show of it: the time spent, the time left, and the pages
	// read (logged from the Kobo's percentage by a trigger on kobo_reading).
	// They show nothing of a look.
	res.stats = !looking && (minutes > 0 ||
		!sameValue(was.SpentMinutes, r.SpentMinutes) || !sameValue(was.RemainMinutes, r.RemainMinutes) ||
		!sameValue(was.ProgressPercent, r.ProgressPercent))
	if res.changed() {
		if err := store.UpdateReadingStateTx(ctx, tx, b.ID, lu, now); err != nil {
			return none, err
		}
	}
	if start != sameSession && was.ProgressPercent != nil && *was.ProgressPercent > 0 {
		// Hardcover's progress is taken over only for books no Kobo has
		// reported progress for (hardcover/seed.go). One has for this book,
		// though that progress is cleared now: without this mark, the last
		// reading's progress could come back from Hardcover.
		if _, err := tx.ExecContext(ctx, "UPDATE reading_states SET progress_seeded_at = COALESCE(progress_seeded_at, ?) WHERE book_id = ?", now, b.ID); err != nil {
			return none, err
		}
	}
	ask := ""
	switch {
	case lu.Status != nil && *lu.Status == "read":
		ask = review.KindRate // finished on the Kobo: stars and a review (owner, 2026-12-19)
	case lu.Status == nil && (cur == "read" || cur == "dnf") && today.Minutes >= marks.RereadMinutes:
		waits, err := waiting(ctx, tx, review.KindReread, b.ID)
		if err != nil {
			return none, err
		}
		if !waits {
			ask = review.KindReread
		}
	}
	if looking && !res.changed() && minutes > 0 {
		then := "That is a look, not reading: nothing changes."
		if ask == review.KindReread {
			then = "The review page asks whether you are rereading it."
		}
		level := slog.LevelInfo
		if src.web() && ask == "" {
			level = slog.LevelDebug // it reports every minute
		}
		slog.Log(ctx, level, fmt.Sprintf("%q was open %s for %d min on %s. %s", b.Title, src.on(), today.Minutes, today.Day, then),
			"code", "KOB-152", "device", src.Key, "book", b.ID)
	}
	if ask == "" {
		return res, nil
	}
	it, err := review.AddTx(ctx, q, review.Item{Kind: ask, BookID: b.ID})
	if err != nil {
		return none, err
	}
	res.asks = it.ID
	return res, nil
}

// share is a Kobo's percentage as a part of 1.
func share(percent *float64) *float64 {
	if percent == nil {
		return nil
	}
	return ptr(min(max(*percent/100, 0), 1))
}
