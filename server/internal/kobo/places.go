package kobo

// Places: where a book is read on, whoever read it last (owner, 2026-12-22).
//
// Every Kobo and the web reader (web.go) has its own last place in
// reading_places. The newest one is the book's place: kobo_reading holds it,
// source_key says whose it is. A source that reports a book without having
// moved in it has no newer place: its minutes and its status count, but where
// another one went on reading since stays (reading.go).
//
// A place that lost to a newer one although it is further ahead is offered:
// the web reader asks once which of the two to keep.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bookserver/internal/epub"
	"bookserver/internal/store"
)

// The web reader's keys beside the Kobos' ids. A place that a window sends too
// late (it had no signal), when another window has moved on, is kept under the
// second one, to be asked about.
const (
	webKey     = -1
	webLateKey = -2
)

// aheadPages is how many pages further a place has to be to be asked about.
const aheadPages = 2

// source is who reports reading: a Kobo or the web reader.
type source struct {
	Key   int64 // kobo_devices.id or webKey
	Name  string
	Since time.Time // when the Kobo was added
}

func (d Device) source() source { return source{Key: d.ID, Name: d.Name, Since: d.CreatedAt} }

func (s source) web() bool { return s.Key == webKey }

// String names the source at the start of a sentence, on in one.
func (s source) String() string {
	if s.web() {
		return "The web reader"
	}
	return fmt.Sprintf("Kobo %q", s.Name)
}

func (s source) on() string {
	if s.web() {
		return "in the web reader"
	}
	return fmt.Sprintf("on Kobo %q", s.Name)
}

// bookPlace is a source's last place in a book.
type bookPlace struct {
	Source  int64
	File    string // "": the source only gave a percentage
	Span    string // "": a page without sentences to name
	Share   *float64
	Percent *float64
	At      time.Time // when the source came there, never in the future
	// Reported is when the source last said anything about the book, by its
	// own clock.
	Reported time.Time
	Offered  bool
}

func (p *bookPlace) same(o *bookPlace) bool {
	if p == nil || o == nil {
		return p == o
	}
	if p.File != o.File || p.Span != o.Span {
		return false
	}
	switch {
	case p.Span != "":
		// A web place at the end of the book (Finished) is another one than the
		// same sentence being read.
		return p.finished() == o.finished()
	case p.Source == webKey && o.Source == webKey:
		return sameValue(p.Share, o.Share) && p.finished() == o.finished()
	}
	return sameValue(p.Percent, o.Percent)
}

func (p *bookPlace) finished() bool { return p.Percent != nil && *p.Percent >= 100 }

// location is the place as a Kobo names it; nil when it has no name.
func (p *bookPlace) location() json.RawMessage {
	if p.File == "" || p.Span == "" {
		return nil
	}
	l, _ := json.Marshal(obj{"Value": p.Span, "Type": "KoboSpan", "Source": p.File})
	return l
}

// placeOf reads a Kobo's bookmark: its place, or nil when it names none.
func placeOf(key int64, location json.RawMessage, percent *float64) *bookPlace {
	p := &bookPlace{Source: key, Percent: percent}
	var l struct{ Source, Value string }
	if len(location) > 0 && json.Unmarshal(location, &l) == nil && l.Source != "" {
		p.File = pagePath(l.Source)
		if strings.HasPrefix(l.Value, "kobo.") {
			p.Span = l.Value
		}
	}
	if p.File == "" && percent == nil {
		return nil
	}
	return p
}

// pagePath is the page file a Kobo means. For a book it has not opened yet it
// puts the book in front and separates with "!": "<book>!OEBPS!Text/a.xhtml",
// or "<book>!!a.xhtml" for a file at the top.
func pagePath(source string) string {
	if _, rest, ok := strings.Cut(source, "!"); ok {
		return strings.ReplaceAll(strings.TrimLeft(rest, "!"), "!", "/")
	}
	return source
}

const placeColumns = "book_id, source_key, file, span, share, percent, at, reported_at, offered"

type rowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// places are a book's places by source.
type places map[int64]*bookPlace

func placesOf(ctx context.Context, q rowsQuerier, bookID int64) (places, error) {
	all, err := loadPlaces(ctx, q, " WHERE book_id = ?", bookID)
	return all[bookID], err
}

func loadPlaces(ctx context.Context, q rowsQuerier, where string, args ...any) (map[int64]places, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+placeColumns+" FROM reading_places"+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]places{}
	for rows.Next() {
		var id int64
		var share, percent sql.NullFloat64
		var reported sql.NullTime
		p := &bookPlace{}
		if err := rows.Scan(&id, &p.Source, &p.File, &p.Span, &share, &percent, &p.At, &reported, &p.Offered); err != nil {
			return nil, err
		}
		p.Reported = p.At
		if reported.Valid {
			p.Reported = reported.Time
		}
		if share.Valid {
			p.Share = &share.Float64
		}
		if percent.Valid {
			p.Percent = &percent.Float64
		}
		if out[id] == nil {
			out[id] = places{}
		}
		out[id][p.Source] = p
	}
	return out, rows.Err()
}

func putPlace(ctx context.Context, tx *sql.Tx, bookID int64, p *bookPlace) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO reading_places (book_id, source_key, file, span, share, percent, at, reported_at, offered)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (book_id, source_key) DO UPDATE SET file = excluded.file, span = excluded.span, share = excluded.share,
			percent = excluded.percent, at = excluded.at, reported_at = excluded.reported_at, offered = excluded.offered`,
		bookID, p.Source, p.File, p.Span, p.Share, p.Percent, p.At.UTC(), p.Reported.UTC(), p.Offered)
	return err
}

// at is when the place kobo_reading holds was come to: before last_modified
// when the source was heard of since without having moved.
func (ps places) at(kr *koboReading) time.Time {
	if p := ps[kr.Source]; p != nil && p.At.Before(kr.LastModified) && sameValue(p.Percent, kr.ProgressPercent) {
		return p.At
	}
	return kr.LastModified
}

// reading is the state of a book that is being read, with the web's place when
// that is the newest. A look in the web reader leaves kobo_reading alone: a
// Kobo must not hear of it. When the book then turns into one being read (here,
// on Hardcover, by a yes to the reread question), the look's place is where it
// goes on, if it is from the day the reading began or later.
func (ps places) reading(kr *koboReading, lib store.Reading) *koboReading {
	p := ps[webKey]
	if lib.Status != "reading" || p == nil || p.finished() || kr != nil && kr.Source == webKey && kr.Status == "Reading" ||
		lib.StartedAt.Valid && store.LookDayOf(p.At) < store.LookDayOf(lib.StartedAt.Time) ||
		kr != nil && kr.Status == "Reading" && !p.At.After(ps.at(kr)) {
		return kr
	}
	return p.take(kr)
}

// take is the state kr with the web's place p in it.
func (p *bookPlace) take(kr *koboReading) *koboReading {
	r := koboReading{TimesStarted: 1}
	if kr != nil {
		r = *kr
	}
	r.Status, r.Source, r.TimesStarted = "Reading", webKey, max(r.TimesStarted, 1)
	r.Location, r.ProgressPercent, r.ContentPercent, r.RemainMinutes = p.location(), p.Percent, nil, nil
	if p.Share != nil {
		r.ContentPercent = ptr(*p.Share * 100)
	}
	if p.At.After(r.LastModified) {
		r.LastModified = p.At
	}
	return &r
}

// adopt writes a web place that became the book's (see reading) into
// kobo_reading. Its pages were counted with the look, not here: the trigger
// that logs them wants a percentage before and after.
func adopt(ctx context.Context, tx *sql.Tx, bookID int64, kr *koboReading) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO kobo_reading (book_id, status, last_modified) VALUES (?1, '', ?2)
		ON CONFLICT (book_id) DO UPDATE SET progress_percent = NULL`, bookID, kr.LastModified); err != nil {
		return err
	}
	return putReading(ctx, tx, bookID, kr)
}

func putReading(ctx context.Context, tx *sql.Tx, bookID int64, r *koboReading) error {
	var loc sql.NullString
	if len(r.Location) > 0 {
		loc = sql.NullString{String: string(r.Location), Valid: true}
	}
	id := func(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: v != 0} }
	_, err := tx.ExecContext(ctx, `INSERT INTO kobo_reading (book_id, device_id, source_key, status, progress_percent,
			content_percent, location, spent_minutes, remaining_minutes, times_started, last_modified)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (book_id) DO UPDATE SET device_id = excluded.device_id, source_key = excluded.source_key, status = excluded.status,
			progress_percent = excluded.progress_percent, content_percent = excluded.content_percent,
			location = excluded.location, spent_minutes = excluded.spent_minutes,
			remaining_minutes = excluded.remaining_minutes, times_started = excluded.times_started,
			last_modified = excluded.last_modified`,
		bookID, id(r.Device), id(r.Source), r.Status, r.ProgressPercent, r.ContentPercent, loc, r.SpentMinutes, r.RemainMinutes,
		r.TimesStarted, r.LastModified)
	return err
}

// placesNow is what a report did to the book's place (applyReadingTx).
type placesNow struct {
	lm, now   time.Time
	moved     bool // the source came to another place
	wins      bool // its place is the book's now
	stale     bool // the source has said something later
	here      *bookPlace
	elsewhere bool // here was another source's
	reading   bool // the book is being read, now that the report is in
	over      bool // that reading is over, or a new one began
}

// keepPlaces records the source's own place, and which other places are to be
// asked about. It tells whether anything the reader shows changed.
func (s *Service) keepPlaces(ctx context.Context, tx *sql.Tx, b *store.BookMeta, ps places, src source, u readingReport, n placesNow) (bool, error) {
	own := ps[src.Key]
	if src.web() && n.stale && n.moved && n.reading && !u.place.finished() {
		late := *u.place
		late.Source, late.At, late.Reported, late.Offered = webLateKey, n.lm, n.lm, true
		if ahead, err := s.ahead(ctx, tx, b, &late, n.here); err != nil || !ahead {
			return false, err
		}
		return true, putPlace(ctx, tx, b.ID, &late)
	}
	if n.stale || own == nil && !n.moved {
		return false, nil
	}
	changed := false
	next := bookPlace{Source: src.Key}
	if own != nil {
		next = *own
	}
	if n.lm.After(next.Reported) {
		next.Reported = n.lm
	}
	if u.place != nil && n.moved {
		was := next
		next = *u.place
		next.At, next.Reported = n.lm, was.Reported
		if n.lm.After(next.Reported) {
			next.Reported = n.lm
		}
		if next.At.After(n.now) {
			next.At = n.now.Truncate(time.Second) // a clock that runs ahead must not win over what follows
		}
		if n.elsewhere && !n.wins && n.reading && !next.finished() {
			var err error
			if next.Offered, err = s.ahead(ctx, tx, b, &next, n.here); err != nil {
				return false, err
			}
		}
		changed = n.wins && (own == nil || !next.same(&was)) || next.Offered || was.Offered
	}
	if n.wins && next.Offered {
		next.Offered, changed = false, true
	}
	if own == nil || next != *own {
		if err := putPlace(ctx, tx, b.ID, &next); err != nil {
			return false, err
		}
	}
	if !n.wins && !n.over {
		return changed, nil
	}
	for key, p := range ps {
		if key == src.Key {
			continue
		}
		offered := p.Offered
		if n.elsewhere && key == n.here.Source && !n.here.finished() {
			// The web reader opened at the Kobo's place, so what it leaves behind
			// was seen; unless it was open before the Kobo got there.
			offered = offered || !src.web() || u.since.Before(p.At)
		}
		if offered = offered && n.reading && !n.over; offered {
			var err error
			if offered, err = s.ahead(ctx, tx, b, p, u.place); err != nil {
				return false, err
			}
		}
		if offered == p.Offered {
			continue
		}
		if _, err := tx.ExecContext(ctx, "UPDATE reading_places SET offered = ? WHERE book_id = ? AND source_key = ?", offered, b.ID, key); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

// newerFor makes the answer to a Kobo look newer than what the Kobo last said
// when the place in it is another source's: a Kobo asks "go to the newer
// place?" only then. It keeps asking until a page is turned on it, for a book
// opened and closed again says nothing about where to read on. A place without
// a name must not look newer: the Kobo would open the book at its start.
func (ps places) newerFor(dev Device, r koboReading) koboReading {
	own := ps[dev.ID]
	if own == nil || r.Status != "Reading" || r.Source == 0 || r.Source == dev.ID {
		return r
	}
	there := placeOf(r.Source, r.Location, r.ProgressPercent)
	switch {
	case there == nil || there.Span == "":
		if r.LastModified.After(own.Reported) {
			r.LastModified = own.Reported
		}
	case (there.File != own.File || there.Span != own.Span) && ts(r.LastModified) <= ts(own.Reported):
		r.LastModified = own.Reported.Add(time.Second)
	}
	return r
}

// ---- in the book file ----

// measures keeps the page files places were last looked up in: the web reader
// reports every few seconds from the same one.
type measures struct {
	mu   sync.Mutex
	last []measured
}

type measured struct {
	sha string
	epub.Measure
}

const keptMeasures = 8

// kepubOf is the book's KEPUB, the only file with places; ok is false when it
// has none (yet).
func kepubOf(b *store.BookMeta) (store.MetaFile, bool) {
	f, ok := b.Files["kepub"]
	return f, ok
}

// measure looks a page file up in the book's KEPUB.
func (s *Service) measure(b *store.BookMeta, file string) (epub.Measure, bool) {
	f, ok := kepubOf(b)
	if !ok || file == "" {
		return epub.Measure{}, false
	}
	s.measures.mu.Lock()
	defer s.measures.mu.Unlock()
	for _, m := range s.measures.last {
		if m.sha == f.SHA256 && m.File == file {
			return m.Measure, true
		}
	}
	book, err := epub.Open(filepath.Join(s.Paths.Root, f.Path))
	if err != nil {
		slog.Warn("Could not look up a reading place in the book file", "code", "KOB-243", "book", b.ID, "err", err)
		return epub.Measure{}, false
	}
	defer book.Close()
	m, ok := book.Measure(file)
	if !ok {
		if plain, err := url.PathUnescape(file); err == nil && plain != file {
			m, ok = book.Measure(plain)
		}
	}
	if !ok {
		return epub.Measure{}, false
	}
	s.measures.last = append(s.measures.last, measured{f.SHA256, m})
	if n := len(s.measures.last); n > keptMeasures {
		s.measures.last = append([]measured(nil), s.measures.last[n-keptMeasures:]...)
	}
	return m, true
}

// fraction is how far into the book a place is, 0..1: from its sentence when
// the book file has it, else from the percentage.
func (s *Service) fraction(b *store.BookMeta, p *bookPlace) (float64, bool) {
	if p.finished() {
		return 1, true
	}
	if m, ok := s.measure(b, p.File); ok {
		if p.Span == "" && p.Share != nil {
			return m.InBook(*p.Share), true
		}
		if _, in, ok := m.At(p.Span); ok {
			return in, true
		}
	}
	if p.Percent == nil {
		return 0, false
	}
	return *share(p.Percent), true
}

// ahead reports whether place p is more than aheadPages further than o.
func (s *Service) ahead(ctx context.Context, q rowQuerier, b *store.BookMeta, p, o *bookPlace) (bool, error) {
	if p == nil || o == nil {
		return false, nil
	}
	at, ok := s.fraction(b, p)
	from, ok2 := s.fraction(b, o)
	if !ok || !ok2 {
		return false, nil
	}
	pages, err := store.BookPages(ctx, q, b.ID)
	return (at-from)*pages > aheadPages, err
}

// wholePercent counts a place like a Kobo: whole percent, not rounded up
// (Libra 2, 2026-12-22: 12.69 % is 12, 13.55 % is 13). Only a finished book
// is at 100.
func wholePercent(fraction float64) *float64 {
	return ptr(min(math.Floor(fraction*100+1e-9), 99))
}

// statusSince is when the book got its status in the library; zero: never.
func statusSince(ctx context.Context, q rowQuerier, bookID int64) (time.Time, error) {
	var at time.Time
	err := q.QueryRowContext(ctx, "SELECT changed_at FROM reading_changes WHERE book_id = ? AND field = 'status'", bookID).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return at, err
}
