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

// koboReadings loads the reading state Kobos last reported, by book id.
func (s *Service) koboReadings(ctx context.Context) (map[int64]*koboReading, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT book_id, status, progress_percent, content_percent, location,
		spent_minutes, remaining_minutes, COALESCE(times_started, 0), last_modified,
		(SELECT progress_seed FROM reading_states rs WHERE rs.book_id = kobo_reading.book_id) FROM kobo_reading`)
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
		spent_minutes, remaining_minutes, COALESCE(times_started, 0), last_modified,
		(SELECT progress_seed FROM reading_states rs WHERE rs.book_id = kobo_reading.book_id) FROM kobo_reading WHERE book_id = ?`, bookID), &id)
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
	if err := sc.Scan(id, &r.Status, &pp, &cp, &loc, &spent, &remain, &r.TimesStarted, &r.LastModified, &r.Seed); err != nil {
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
	return s.withPlace(b, seedReading(b, kr)), nil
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
	EntitlementID   string `json:"EntitlementId"`
	LastModified    string `json:"LastModified"`
	CurrentBookmark *struct {
		LastModified                 string          `json:"LastModified"`
		ProgressPercent              *float64        `json:"ProgressPercent"`
		ContentSourceProgressPercent *float64        `json:"ContentSourceProgressPercent"`
		Location                     json.RawMessage `json:"Location"`
	} `json:"CurrentBookmark"`
	Statistics *struct {
		LastModified         string `json:"LastModified"`
		SpentReadingMinutes  *int64 `json:"SpentReadingMinutes"`
		RemainingTimeMinutes *int64 `json:"RemainingTimeMinutes"`
	} `json:"Statistics"`
	StatusInfo *struct {
		LastModified        string `json:"LastModified"`
		Status              string `json:"Status"`
		TimesStartedReading *int64 `json:"TimesStartedReading"`
	} `json:"StatusInfo"`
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
	var res readingApplied
	st, err := s.Settings(ctx)
	if err != nil {
		return res, err
	}
	// All or nothing: if the library's part failed after the Kobo's Finished was
	// stored, the Kobo's next try would look like a repeat and change nothing.
	err = s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		var err error
		res, err = s.applyReadingTx(ctx, q, tx, dev, b, u, st)
		return err
	})
	if err != nil {
		return readingApplied{}, err
	}
	if s.Review != nil && res.asks != 0 {
		s.Review.Added(res.asks)
	}
	if !res.changed() {
		return res, nil
	}
	s.readingApplied(ctx, dev, b.ID, b.Title, res)
	return res, nil
}

// readingApplied follows up a change a Kobo made to a book's reading state in
// the library, once it is stored.
func (s *Service) readingApplied(ctx context.Context, dev Device, bookID int64, title string, res readingApplied) {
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
	slog.Info(fmt.Sprintf("Reading on Kobo %q: %q is %s.", dev.Name, title, strings.Join(what, ", ")),
		"code", "KOB-150", "device", dev.ID, "book", bookID, "koboStatus", res.koboStatus)
}

// libraryReading is the book's status, progress and finish date in
// reading_states, as the transaction sees them ("want" when it has no row).
func libraryReading(ctx context.Context, q rowQuerier, bookID int64) (store.Reading, error) {
	r := store.Reading{Status: "want"}
	err := q.QueryRowContext(ctx, "SELECT status, progress, finished_at FROM reading_states WHERE book_id = ?", bookID).
		Scan(&r.Status, &r.Progress, &r.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return r, err
}

// minutesSince is the reading time a Kobo's report adds. total is that Kobo's
// own running total for the book, so it is compared with the last one from the
// same Kobo, never another's (BS-30). A lower total (the book was reset on
// that Kobo) is the new start.
//
// The first total counts when it can have been read that day since the Kobo
// was added: a Kobo reports a new book only after the first minutes in it (9
// of them on a Libra 2). A longer one belongs to no one day; it comes back as
// undated and is not counted.
func minutesSince(ctx context.Context, tx *sql.Tx, bookID int64, dev Device, total int64, at time.Time) (step, undated int64, err error) {
	var last int64
	err = tx.QueryRowContext(ctx, "SELECT spent_minutes FROM kobo_device_minutes WHERE book_id = ? AND device_key = ?",
		bookID, dev.ID).Scan(&last)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		l := at.In(time.Local)
		since := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.Local)
		if dev.CreatedAt.After(since) {
			since = dev.CreatedAt
		}
		if time.Duration(total)*time.Minute <= at.Sub(since)+clockSlack {
			step = max(total, 0)
		} else {
			undated = total
		}
	case err != nil:
		return 0, 0, err
	default:
		step = max(total-last, 0)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO kobo_device_minutes (book_id, device_key, spent_minutes) VALUES (?, ?, ?)
		ON CONFLICT (book_id, device_key) DO UPDATE SET spent_minutes = excluded.spent_minutes`, bookID, dev.ID, total)
	return step, undated, err
}

func (s *Service) applyReadingTx(ctx context.Context, q *dbq.Queries, tx *sql.Tx, dev Device, b *store.BookMeta, u readingUpdate, marks Settings) (readingApplied, error) {
	var none readingApplied
	prev, err := koboReadingOf(ctx, tx, b.ID)
	if err != nil {
		return none, err
	}
	lib, err := libraryReading(ctx, tx, b.ID)
	if err != nil {
		return none, err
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
		st, err := deviceStatus(ctx, tx, dev.ID, b.UUID)
		if err != nil {
			return none, err
		}
		if st != "" {
			r.Status = st
		}
	}
	lm := now
	if t, ok := parseTS(u.LastModified); ok {
		lm = t
	}
	// A Kobo whose clock runs ahead would otherwise lock the book: every
	// later report looks older than the one it sent. Times in the future
	// count as now, and a stored one in the future no longer blocks.
	if lm.After(now.Add(clockSlack)) {
		slog.Warn(fmt.Sprintf("Kobo %q reported reading %q at %s, which is in the future; its clock may be wrong. Using the server's time.",
			dev.Name, b.Title, lm.Format(time.RFC3339)), "code", "KOB-232", "device", dev.ID, "book", b.ID)
		lm = now.Truncate(time.Second) // Kobo times have whole seconds; the next report must not look older
	}
	// An older report (say from a second Kobo that was offline) does not
	// overwrite a newer one.
	if prev != nil && lm.Before(prev.LastModified) && !prev.LastModified.After(now.Add(clockSlack)) {
		return none, nil
	}
	r.LastModified = lm

	// Another reading of the book starts without the last one's place: the
	// position, the percentages and the time left go before this report's own
	// are taken. Kept, a report without a bookmark would put a reread at the
	// last page and 100 %, here, on Hardcover and on other Kobos. The time
	// spent is the Kobo's running total and stays.
	start, err := sessionOf(ctx, tx, dev.ID, b.UUID, prev, u, lm)
	if err != nil {
		return none, err
	}
	if start != sameSession {
		r.Location, r.ProgressPercent, r.ContentPercent, r.RemainMinutes = nil, nil, nil, nil
	}

	statusChanged := false // against what Kobos last reported for the book
	finishedNow := false   // this Kobo went to Finished with this update
	if reported {
		si := u.StatusInfo
		statusChanged = si.Status != r.Status
		if si.Status == "Finished" {
			// What counts is the status this Kobo had, be it from its own
			// report or sent to it by a sync.
			last, err := deviceStatus(ctx, tx, dev.ID, b.UUID)
			if err != nil {
				return none, err
			}
			if last == "" && prev != nil {
				last = prev.Status
			}
			finishedNow = last != "Finished"
		}
		r.Status = si.Status
		if si.TimesStartedReading != nil {
			r.TimesStarted = *si.TimesStartedReading
		}
	}
	if cb := u.CurrentBookmark; cb != nil {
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
	if st := u.Statistics; st != nil {
		if st.SpentReadingMinutes != nil {
			r.SpentMinutes = st.SpentReadingMinutes
		}
		if st.RemainingTimeMinutes != nil {
			r.RemainMinutes = st.RemainingTimeMinutes
		}
	}

	var pp, cp sql.NullFloat64
	if r.ProgressPercent != nil {
		pp = sql.NullFloat64{Float64: *r.ProgressPercent, Valid: true}
	}
	if r.ContentPercent != nil {
		cp = sql.NullFloat64{Float64: *r.ContentPercent, Valid: true}
	}
	var loc sql.NullString
	if len(r.Location) > 0 {
		loc = sql.NullString{String: string(r.Location), Valid: true}
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO kobo_reading (book_id, device_id, status, progress_percent,
			content_percent, location, spent_minutes, remaining_minutes, times_started, last_modified)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (book_id) DO UPDATE SET device_id = excluded.device_id, status = excluded.status,
			progress_percent = excluded.progress_percent, content_percent = excluded.content_percent,
			location = excluded.location, spent_minutes = excluded.spent_minutes,
			remaining_minutes = excluded.remaining_minutes, times_started = excluded.times_started,
			last_modified = excluded.last_modified`,
		b.ID, dev.ID, r.Status, pp, cp, loc, r.SpentMinutes, r.RemainMinutes, r.TimesStarted, r.LastModified); err != nil {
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
		if minutes, undated, err = minutesSince(ctx, tx, b.ID, dev, *st.SpentReadingMinutes, r.LastModified); err != nil {
			return none, err
		}
	}
	// Reading, or only a look into a book that is not being read here (owner,
	// 2026-12-22)? The last minutes in a book finished that day are reading.
	looking := cur != "reading" &&
		!(cur == "read" && r.Status == "Finished" && lib.FinishedAt.Valid && store.LookDayOf(lib.FinishedAt.Time) == store.LookDayOf(lm))
	var today store.LookDay // the looks of the report's day, this one included
	if looking {
		from := was.ProgressPercent
		if start != sameSession {
			from = nil
		}
		moved := r.ProgressPercent != nil && !sameValue(from, r.ProgressPercent)
		if minutes > 0 || moved {
			look := store.Look{BookID: b.ID, At: lm, Minutes: minutes}
			if moved {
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
	switch r.Status {
	case "Finished":
		// Only the change to Finished counts. A repeated or merely stored
		// Finished leaves a status set in the library or on Hardcover since
		// then (a reread, DNF) alone (owner, 2026-12-19).
		if finishedNow && cur != "read" {
			lu.Status, lu.LooksFrom = ptr("read"), &lm
		}
	case "Reading":
		// A book to read is being read from the first day with enough minutes
		// in it. Looks on different days do not add up. (Time the Kobo spent
		// on unknown days is more than a day's worth: that is no look.)
		if cur == "want" && max(today.Minutes, undated) >= marks.ReadingMinutes {
			lu.Status = ptr("reading")
		}
		if r.ProgressPercent != nil && (cur == "reading" || lu.Status != nil) {
			p := *share(r.ProgressPercent)
			seed, err := progressSeed(ctx, tx, b.ID)
			if err != nil {
				return none, err
			}
			switch {
			case behindSeed(*r.ProgressPercent, seed):
				// Progress taken over from Hardcover: a Kobo that opened the
				// book at the start does not wind it back (owner, 2026-12-18).
				slog.Debug(fmt.Sprintf("Kobo %q is at %.0f%% in %q, behind the %.0f%% taken over from Hardcover; the library keeps %.0f%% until the Kobo passes it.",
					dev.Name, p*100, b.Title, seed.Float64*100, seed.Float64*100),
					"code", "KOB-151", "device", dev.ID, "book", b.ID)
			case !lib.Progress.Valid || lib.Progress.Float64 != p:
				lu.Progress = &p
			}
			if seed.Valid && !behindSeed(*r.ProgressPercent, seed) {
				seedPassed = true
			}
		}
	case "ReadyToRead":
		if statusChanged && (cur == "reading" || cur == "read") {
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
		if today.Minutes > 0 && *lu.Status == "reading" {
			at = today.Start // the day it was really begun, not the first look into it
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
	if reported {
		// Set when the Kobo opened the book with this report. Not while a Finished
		// is on the way to it: it may just read on (maybeNew), or have read before
		// that went out.
		var opened *time.Time
		if u.StatusInfo.Status == "Reading" {
			last, err := deviceStatus(ctx, tx, dev.ID, b.UUID)
			if err != nil {
				return none, err
			}
			if start == newSession || start == sameSession && last != "Reading" && last != "Finished" {
				opened = &now
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE kobo_device_books SET kobo_status = ?, opened_at = COALESCE(?, opened_at)
			WHERE device_id = ? AND book_uuid = ?`, u.StatusInfo.Status, opened, dev.ID, b.UUID); err != nil {
			return none, err
		}
		// It also wins over a status on the way to the Kobo.
		if _, err := tx.ExecContext(ctx, `UPDATE kobo_sync_pending SET kobo_status = ?, opened_at = COALESCE(?, opened_at)
			WHERE device_id = ? AND kind = 'book' AND item = ? AND op = 'put'`, u.StatusInfo.Status, opened, dev.ID, b.UUID); err != nil {
			return none, err
		}
		if start == maybeNew {
			// Kept until the next sync says whether the Finished arrived: as
			// Reading, since the book was opened (receipts.go, confirm).
			if _, err := tx.ExecContext(ctx, `UPDATE kobo_sync_pending SET kobo_status = 'Reading', sent_at = ?, opened_at = ?
				WHERE device_id = ? AND kind = 'book' AND item = ? AND op = 'status'`, at, now, dev.ID, b.UUID); err != nil {
				return none, err
			}
		} else if _, err := tx.ExecContext(ctx, `DELETE FROM kobo_sync_pending
			WHERE device_id = ?1 AND kind = 'book' AND item = ?2 AND op = 'status' AND NOT (kobo_status = 'Reading' AND ?3 = 'Reading')`,
			dev.ID, b.UUID, u.StatusInfo.Status); err != nil {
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
	res := readingApplied{update: lu, koboStatus: r.Status, stats: !looking && (minutes > 0 ||
		!sameValue(was.SpentMinutes, r.SpentMinutes) || !sameValue(was.RemainMinutes, r.RemainMinutes) ||
		!sameValue(was.ProgressPercent, r.ProgressPercent))}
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
		slog.InfoContext(ctx, fmt.Sprintf("%q was open on Kobo %q for %d min on %s. %s", b.Title, dev.Name, today.Minutes, today.Day, then),
			"code", "KOB-152", "device", dev.ID, "book", b.ID)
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
