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

func (s *Service) koboReading(ctx context.Context, bookID int64) (*koboReading, error) {
	var id int64
	r, err := scanReading(s.Store.R.QueryRowContext(ctx, `SELECT book_id, status, progress_percent, content_percent, location,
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
func (s *Service) currentReading(ctx context.Context, b *store.BookMeta) (koboReading, error) {
	kr, err := s.koboReading(ctx, b.ID)
	if err != nil {
		return koboReading{}, err
	}
	r := seedReading(b, kr)
	return r, nil
}

// progressSeed is the progress taken over from Hardcover that still guards
// the book against lower Kobo reports (NULL: none).
func (s *Service) progressSeed(ctx context.Context, bookID int64) (sql.NullFloat64, error) {
	var seed sql.NullFloat64
	err := s.Store.R.QueryRowContext(ctx, "SELECT progress_seed FROM reading_states WHERE book_id = ?", bookID).Scan(&seed)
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
func (s *Service) deviceStatus(ctx context.Context, deviceID int64, bookUUID string) (string, error) {
	var st string
	err := s.Store.R.QueryRowContext(ctx, `SELECT COALESCE(kobo_status, '') FROM (
			SELECT kobo_status, CASE op WHEN 'status' THEN 0 ELSE 2 END AS rank, receipt FROM kobo_sync_pending
			WHERE device_id = ?1 AND kind = 'book' AND item = ?2 AND op IN ('put', 'status')
			UNION ALL SELECT kobo_status, 1, 0 FROM kobo_device_books WHERE device_id = ?1 AND book_uuid = ?2
		) ORDER BY rank, receipt DESC LIMIT 1`, deviceID, bookUUID).Scan(&st)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return st, err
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

// applyReading stores what a Kobo reported for a book and carries it into
// the library's reading status. It returns whether the library changed.
func (s *Service) applyReading(ctx context.Context, dev Device, b *store.BookMeta, u readingUpdate) (bool, error) {
	prev, err := s.koboReading(ctx, b.ID)
	if err != nil {
		return false, err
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
		st, err := s.deviceStatus(ctx, dev.ID, b.UUID)
		if err != nil {
			return false, err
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
		return false, nil
	}
	r.LastModified = lm

	statusChanged := false // against what Kobos last reported for the book
	finishedNow := false   // this Kobo went to Finished with this update
	if reported {
		si := u.StatusInfo
		statusChanged = si.Status != r.Status
		if si.Status == "Finished" {
			// What counts is the status this Kobo had, be it from its own
			// report or sent to it by a sync.
			last, err := s.deviceStatus(ctx, dev.ID, b.UUID)
			if err != nil {
				return false, err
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

	// Into the library: the Kobo is where reading happens.
	var lu store.ReadingUpdate
	seedPassed := false
	cur := b.Reading.Status
	switch r.Status {
	case "Finished":
		// Only the change to Finished counts. A repeated or merely stored
		// Finished leaves a status set in the library or on Hardcover since
		// then (a reread, DNF) alone (owner, 2026-12-19).
		if finishedNow && cur != "read" {
			lu.Status = ptr("read")
		}
	case "Reading":
		if cur != "reading" && (statusChanged || cur == "want") {
			lu.Status = ptr("reading")
		}
		if r.ProgressPercent != nil && (cur == "reading" || lu.Status != nil) {
			p := min(max(*r.ProgressPercent/100, 0), 1)
			seed, err := s.progressSeed(ctx, b.ID)
			if err != nil {
				return false, err
			}
			switch {
			case behindSeed(*r.ProgressPercent, seed):
				// Progress taken over from Hardcover: a Kobo that opened the
				// book at the start does not wind it back (owner, 2026-12-18).
				slog.Debug(fmt.Sprintf("Kobo %q is at %.0f%% in %q, behind the %.0f%% taken over from Hardcover; the library keeps %.0f%% until the Kobo passes it.",
					dev.Name, p*100, b.Title, seed.Float64*100, seed.Float64*100),
					"code", "KOB-151", "device", dev.ID, "book", b.ID)
			case !b.Reading.Progress.Valid || b.Reading.Progress.Float64 != p:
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
	changed := lu.Status != nil || lu.Progress != nil
	if lu.Status != nil {
		// Start and finish are when it happened on the Kobo, not when it synced.
		at := lm
		// A status the Kobo had all along (the book went back to want here)
		// carries its old time; this reading began with the report.
		if finishedNow || statusChanged {
			if t, ok := parseTS(u.StatusInfo.LastModified); ok && !t.After(now) {
				at = t
			}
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
	var prompt int64
	// All or nothing: if the library's part failed after the Kobo's Finished was
	// stored, the Kobo's next try would look like a repeat and change nothing.
	err = s.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO kobo_reading (book_id, device_id, status, progress_percent,
				content_percent, location, spent_minutes, remaining_minutes, times_started, last_modified)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (book_id) DO UPDATE SET device_id = excluded.device_id, status = excluded.status,
				progress_percent = excluded.progress_percent, content_percent = excluded.content_percent,
				location = excluded.location, spent_minutes = excluded.spent_minutes,
				remaining_minutes = excluded.remaining_minutes, times_started = excluded.times_started,
				last_modified = excluded.last_modified`,
			b.ID, dev.ID, r.Status, pp, cp, loc, r.SpentMinutes, r.RemainMinutes, r.TimesStarted, r.LastModified); err != nil {
			return err
		}
		if reported {
			if _, err := tx.ExecContext(ctx, `UPDATE kobo_device_books SET kobo_status = ? WHERE device_id = ? AND book_uuid = ?`,
				u.StatusInfo.Status, dev.ID, b.UUID); err != nil {
				return err
			}
			// It also wins over a status on the way to the Kobo.
			if _, err := tx.ExecContext(ctx, `UPDATE kobo_sync_pending SET kobo_status = ?
				WHERE device_id = ? AND kind = 'book' AND item = ? AND op = 'put'`, u.StatusInfo.Status, dev.ID, b.UUID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM kobo_sync_pending WHERE device_id = ? AND kind = 'book' AND item = ? AND op = 'status'`,
				dev.ID, b.UUID); err != nil {
				return err
			}
		}
		if seedPassed {
			if _, err := tx.ExecContext(ctx, "UPDATE reading_states SET progress_seed = NULL WHERE book_id = ?", b.ID); err != nil {
				return err
			}
		}
		if !changed {
			return nil
		}
		if err := store.UpdateReadingStateTx(ctx, tx, b.ID, lu, now); err != nil {
			return err
		}
		if lu.Status == nil || *lu.Status != "read" {
			return nil
		}
		// Finished on the Kobo: ask for stars and a review (owner, 2026-12-19).
		it, err := review.AddTx(ctx, q, review.Item{Kind: review.KindRate, BookID: b.ID})
		prompt = it.ID
		return err
	})
	if err != nil {
		return false, err
	}
	if !changed {
		return false, nil
	}
	if s.Review != nil {
		if prompt != 0 {
			s.Review.Added(prompt)
		}
		s.Review.CloseRated(ctx, b.ID)
	}
	var what []string
	if lu.Status != nil {
		what = append(what, "now "+map[string]string{"read": "read", "reading": "reading", "want": "want to read"}[*lu.Status])
	}
	if lu.Progress != nil {
		what = append(what, fmt.Sprintf("at %.0f%%", *lu.Progress*100))
	}
	slog.Info(fmt.Sprintf("Reading on Kobo %q: %q is %s.", dev.Name, b.Title, strings.Join(what, ", ")),
		"code", "KOB-150", "device", dev.ID, "book", b.ID, "koboStatus", r.Status)
	return true, nil
}
