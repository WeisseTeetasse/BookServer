package kobo

// The web reader (owner, 2026-12-22) reports what a reader window saw, and its
// reports go through the rules for the Kobos' (reading.go, looks.go): one more
// source, with the key webKey. What is its own is here: it knows sentences and
// seconds instead of percentages and minutes, and it can look something up
// without going there.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"bookserver/internal/epub"
	"bookserver/internal/readertype"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// WebReport is what a reader window saw. Seconds are running totals of the
// window's session.
type WebReport struct {
	Session       string
	At            time.Time
	File, Span    string  // Span "": a page without a sentence to name
	Share         float64 // how far into the file, for a page without one
	Seconds       int64
	Lookup        bool // jumped here to look something up
	LookupSeconds int64
	Finished      bool
}

// WebPlace is a place as the web reader shows it.
type WebPlace struct {
	File, Span string
	Share      *float64 // when Span is ""
	Percent    *float64
	At         time.Time
	Web        bool // from the web reader, else from a Kobo
}

// WebPlaces is where to read on: the newest place, and an older one further
// ahead to ask about.
type WebPlaces struct {
	Place, Other  *WebPlace
	LookupMinutes int64
}

// placeIn is the place of a sentence or a page in the book file; nil when the
// file has no such (the book was replaced since the window was opened).
func (s *Service) placeIn(b *store.BookMeta, r WebReport) *bookPlace {
	m, ok := s.measure(b, r.File)
	if !ok {
		return nil
	}
	p := &bookPlace{Source: webKey, File: r.File, Span: r.Span}
	in, book := min(max(r.Share, 0), 1), 0.0
	if r.Span != "" {
		if in, book, ok = m.At(r.Span); !ok {
			return nil
		}
	} else {
		book = m.InBook(in)
	}
	p.Share, p.Percent = &in, wholePercent(book)
	if r.Finished {
		p.Percent = ptr(100.0)
	}
	return p
}

// WebReading takes a report of the web reader.
func (s *Service) WebReading(ctx context.Context, b *store.BookMeta, r WebReport) error {
	st, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	at := r.At.UTC()
	if at.After(now) {
		at = now
	}
	at = at.Truncate(time.Second) // as a Kobo's
	there := s.placeIn(b, r)
	res, err := s.applyReport(ctx, source{Key: webKey}, b, func(ctx context.Context, tx *sql.Tx) (readingReport, error) {
		return webSession(ctx, tx, b, r, there, at, st)
	})
	if err != nil {
		return err
	}
	if (res.changed() || res.stats) && s.Library != nil {
		s.Library("updated", []int64{b.ID})
	}
	if res.changed() && s.ReadingChanged != nil {
		s.ReadingChanged(context.WithoutCancel(ctx), []int64{b.ID})
	}
	return nil
}

// webSession keeps the window's session and puts its report into a Kobo's
// words.
func webSession(ctx context.Context, tx *sql.Tx, b *store.BookMeta, r WebReport, there *bookPlace, at time.Time, st Settings) (readingReport, error) {
	var none readingReport
	var book int64
	var was bookPlace
	var share sql.NullFloat64
	var started time.Time
	err := tx.QueryRowContext(ctx, "SELECT book_id, started_at, file, span, share FROM web_reading_sessions WHERE id = ?", r.Session).
		Scan(&book, &started, &was.File, &was.Span, &share)
	fresh := errors.Is(err, sql.ErrNoRows)
	switch {
	case fresh:
		started = at.Add(-time.Duration(r.Seconds) * time.Second)
	case err != nil:
		return none, err
	case book != b.ID:
		return none, fmt.Errorf("%w: the session belongs to another book", readertype.ErrInvalid)
	}
	was.Source = webKey
	if share.Valid {
		was.Share = &share.Float64
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO web_reading_sessions (id, book_id, started_at, last_at, seconds, lookup_seconds) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET last_at = MAX(last_at, excluded.last_at), seconds = MAX(seconds, excluded.seconds), lookup_seconds = excluded.lookup_seconds`,
		r.Session, b.ID, started, at, r.Seconds, r.LookupSeconds); err != nil {
		return none, err
	}
	var seconds int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(seconds), 0) FROM web_reading_sessions WHERE book_id = ?", b.ID).Scan(&seconds); err != nil {
		return none, err
	}

	when := ts(at)
	out := readingReport{since: started}
	out.LastModified = when
	out.StatusInfo = &statusInfo{LastModified: when, Status: "Reading"}
	out.Statistics = &statistics{LastModified: when, SpentReadingMinutes: ptr(seconds / 60)}
	// Something looked up moves no place until it was read for as long as makes
	// a book one that is being read.
	if there == nil || r.Lookup && !r.Finished && r.LookupSeconds < st.ReadingMinutes*60 {
		return out, nil
	}
	if r.Finished {
		out.StatusInfo.Status = "Finished"
	}
	out.place = there
	out.CurrentBookmark = &currentBookmark{LastModified: when, ProgressPercent: there.Percent, Location: there.location()}
	if there.Share != nil {
		out.CurrentBookmark.ContentSourceProgressPercent = ptr(*there.Share * 100)
	}
	if fresh || was.File == "" {
		// A window that opens where the book was left has not moved.
		if was, err = webStart(ctx, tx, b.ID); err != nil {
			return none, err
		}
	} else if ps, err := placesOf(ctx, tx, b.ID); err != nil {
		return none, err
	} else if own := ps[webKey]; own != nil {
		was.Percent = own.Percent // finished?
	}
	if was.Percent == nil {
		was.Percent = ptr(0.0)
	}
	out.still = there.same(&was)
	_, err = tx.ExecContext(ctx, "UPDATE web_reading_sessions SET file = ?, span = ?, share = ? WHERE id = ?", there.File, there.Span, there.Share, r.Session)
	return out, err
}

// webStart is the place a new window opens at.
func webStart(ctx context.Context, tx *sql.Tx, bookID int64) (bookPlace, error) {
	lib, err := libraryReading(ctx, tx, bookID)
	if err != nil {
		return bookPlace{}, err
	}
	kr, err := koboReadingOf(ctx, tx, bookID)
	if err != nil {
		return bookPlace{}, err
	}
	ps, err := placesOf(ctx, tx, bookID)
	if err != nil {
		return bookPlace{}, err
	}
	since, err := statusSince(ctx, tx, bookID)
	if err != nil {
		return bookPlace{}, err
	}
	if p := ps.readOn(kr, lib, since); p != nil {
		p.Source = webKey
		return *p, nil
	}
	return bookPlace{}, nil
}

// readOn is the place where a book is read on, nil when there is none: at the
// start, or because it is finished. In a book being read it is the newest
// one. In others it is that of a look, which a new status ends; only a book
// given up keeps where that was.
func (ps places) readOn(kr *koboReading, lib store.Reading, since time.Time) *bookPlace {
	var p *bookPlace
	if lib.Status == "reading" {
		kr = ps.reading(kr, lib)
		if kr == nil || kr.Status != "Reading" || koboBehindSeed(kr) {
			return nil // Hardcover's progress, if any
		}
		since = time.Time{}
	} else if lib.Status == "dnf" {
		since = time.Time{}
	}
	if kr != nil && kr.Status == "Reading" {
		if p = placeOf(kr.Source, kr.Location, kr.ProgressPercent); p != nil {
			p.At = ps.at(kr)
			if o := ps[kr.Source]; o != nil {
				p.Share = o.Share
				if p.File == "" || p.Span == "" && o.File != "" {
					p.File, p.Span = o.File, o.Span
				}
			}
			if p.At.Before(since) {
				p = nil
			}
		}
	}
	if web := ps[webKey]; web != nil && lib.Status != "reading" && !web.At.Before(since) && (p == nil || !web.At.Before(p.At)) {
		w := *web
		p = &w
	}
	if p == nil || p.finished() {
		return nil
	}
	return p
}

// Places is where to read the book on in the web reader. The book must have a
// KEPUB.
func (s *Service) Places(ctx context.Context, b *store.BookMeta) (WebPlaces, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return WebPlaces{}, err
	}
	out := WebPlaces{LookupMinutes: st.ReadingMinutes}
	kr, err := koboReadingOf(ctx, s.Store.R, b.ID)
	if err != nil {
		return out, err
	}
	ps, err := placesOf(ctx, s.Store.R, b.ID)
	if err != nil {
		return out, err
	}
	since, err := statusSince(ctx, s.Store.R, b.ID)
	if err != nil {
		return out, err
	}
	p := ps.readOn(kr, b.Reading, since)
	if p == nil && b.Reading.Status == "reading" {
		// What a Kobo would be told: the progress taken over from Hardcover.
		r := seedReading(b, ps.reading(kr, b.Reading))
		if r.Status == "Reading" && r.ProgressPercent != nil && *r.ProgressPercent > 0 && *r.ProgressPercent < 100 {
			p = &bookPlace{Percent: r.ProgressPercent, At: r.LastModified}
		}
	}
	out.Place = s.webPlace(b, p)
	if p == nil || b.Reading.Status != "reading" {
		return out, nil
	}
	other, err := s.offered(ctx, s.Store.R, b, ps, p)
	if err != nil {
		return out, err
	}
	out.Other = s.webPlace(b, other)
	return out, nil
}

// offered is the furthest place to be asked about beside p; nil: none.
func (s *Service) offered(ctx context.Context, q rowQuerier, b *store.BookMeta, ps places, p *bookPlace) (*bookPlace, error) {
	var best *bookPlace
	for _, o := range ps {
		if !o.Offered || o.Source == p.Source {
			continue
		}
		is, err := s.ahead(ctx, q, b, o, p)
		if err != nil {
			return nil, err
		}
		if !is {
			continue
		}
		if best != nil {
			f, _ := s.fraction(b, o)
			if g, _ := s.fraction(b, best); f <= g {
				continue
			}
		}
		best = o
	}
	return best, nil
}

// webPlace is a place the reader can open: one whose sentence the book file
// does not have (it was replaced) is looked up by its percentage.
func (s *Service) webPlace(b *store.BookMeta, p *bookPlace) *WebPlace {
	if p == nil {
		return nil
	}
	out := &WebPlace{File: p.File, Span: p.Span, Percent: p.Percent, At: p.At, Web: p.Source < 0}
	if m, ok := s.measure(b, p.File); ok {
		out.File = m.File
		if _, _, ok := m.At(p.Span); ok {
			return out
		}
		if p.Span == "" && p.Share != nil {
			out.Share = p.Share
			return out
		}
		if p.Percent != nil {
			if in := m.InFile(*p.Percent / 100); in > 0 && in < 1 && !m.HasSpans() {
				out.Span, out.Share = "", &in
				return out
			}
		}
	}
	f, ok := kepubOf(b)
	if !ok || p.Percent == nil {
		return nil
	}
	book, err := epub.Open(filepath.Join(s.Paths.Root, f.Path))
	if err != nil {
		return nil
	}
	defer book.Close()
	if at, ok := book.KoboPlace(*p.Percent / 100); ok {
		out.File, out.Span = at.File, at.Span
		return out
	}
	file, in, ok := book.FileAt(*p.Percent / 100)
	if !ok {
		return nil
	}
	out.File, out.Span, out.Share = file, "", &in
	return out
}

// KeepPlace answers which of the two places to read on from: the newest, or
// (other) the one further ahead whose time was at.
func (s *Service) KeepPlace(ctx context.Context, b *store.BookMeta, other bool, at time.Time) error {
	now := time.Now().UTC().Truncate(time.Second)
	res := readingApplied{koboStatus: "Reading"}
	err := s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
		conflict := fmt.Errorf("%w: there is no such place to choose any more", readertype.ErrConflict)
		lib, err := libraryReading(ctx, tx, b.ID)
		if err != nil {
			return err
		}
		stored, err := koboReadingOf(ctx, tx, b.ID)
		if err != nil {
			return err
		}
		ps, err := placesOf(ctx, tx, b.ID)
		if err != nil {
			return err
		}
		kr := ps.reading(stored, lib)
		p := ps.readOn(stored, lib, time.Time{})
		if p == nil || lib.Status != "reading" {
			return conflict
		}
		o, err := s.offered(ctx, tx, b, ps, p)
		if err != nil {
			return err
		}
		if o == nil || !o.At.Equal(at) {
			return conflict
		}
		if _, err := tx.ExecContext(ctx, "UPDATE reading_places SET offered = 0 WHERE book_id = ?", b.ID); err != nil {
			return err
		}
		if !other {
			return nil
		}
		if o.Source == webLateKey {
			o.Source = webKey
			if _, err := tx.ExecContext(ctx, "DELETE FROM reading_places WHERE book_id = ? AND source_key = ?", b.ID, webLateKey); err != nil {
				return err
			}
		}
		r := *kr
		r.Source, r.Location, r.ProgressPercent, r.ContentPercent, r.RemainMinutes = o.Source, o.location(), o.Percent, nil, nil
		if o.Share != nil {
			r.ContentPercent = ptr(*o.Share * 100)
		}
		// The pages up to there were read back then (the trigger logs them at
		// last_modified); that it is the book's place is news from now.
		r.LastModified = o.At
		if err := putReading(ctx, tx, b.ID, &r); err != nil {
			return err
		}
		r.LastModified = now
		if err := putReading(ctx, tx, b.ID, &r); err != nil {
			return err
		}
		o.At, o.Offered = now, false
		if err := putPlace(ctx, tx, b.ID, o); err != nil {
			return err
		}
		to := share(o.Percent)
		if to == nil || lib.Progress.Valid && lib.Progress.Float64 == *to {
			return nil
		}
		res.update.Progress = to
		return store.UpdateReadingStateTx(ctx, tx, b.ID, res.update, now)
	})
	if err != nil {
		return err
	}
	if s.PlaceChanged != nil {
		s.PlaceChanged(b.ID)
	}
	if !res.changed() {
		return nil
	}
	s.readingApplied(ctx, source{Key: webKey}, b.ID, b.Title, res)
	if s.Library != nil {
		s.Library("updated", []int64{b.ID})
	}
	if s.ReadingChanged != nil {
		s.ReadingChanged(context.WithoutCancel(ctx), []int64{b.ID})
	}
	return nil
}
