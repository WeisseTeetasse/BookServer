package reader

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"bookserver/internal/kobo"
	"bookserver/internal/readertype"
	"bookserver/internal/store"
)

// Where a place or a highlight comes from.
const (
	SourceKobo = "kobo"
	SourceWeb  = "web"
)

// Place is a place in a book.
type Place struct {
	File string // chapter path in the book file
	Span string // first sentence, "" in a chapter without sentence spans
	// Share is how far into the chapter (0 to 1), set when Span is "".
	Share   *float64
	Percent *float64 // of the book, 0 to 100 as the Kobo counts
	At      time.Time
	From    string // SourceKobo or SourceWeb
}

// Places is where to read on.
type Places struct {
	Place *Place // the newest; nil when never read
	// Other is an older place further ahead, to ask about; nil if none.
	Other *Place
	// LookupMinutes is how long a looked-up passage is read before the place
	// moves there.
	LookupMinutes int
}

// Report is what the reader window saw. Seconds and LookupSeconds are running
// totals of the session, so a report sent twice does no harm.
type Report struct {
	Session       string
	At            time.Time
	File          string
	Span          string // "" in a chapter without sentence spans
	Page, Pages   int    // screens of the chapter, Page from 1
	Seconds       int
	Lookup        bool
	LookupSeconds int
	Finished      bool
}

// span is a sentence's name in a KEPUB.
var span = regexp.MustCompile(`^kobo\.\d+\.\d+$`)

// Where is the place to read on from.
func (s *Service) Where(ctx context.Context, bookID int64) (Places, error) {
	b, err := s.book(ctx, bookID)
	if err != nil {
		return Places{}, err
	}
	w, err := s.Kobo.Places(ctx, b)
	if err != nil {
		return Places{}, err
	}
	return Places{Place: placeOf(w.Place), Other: placeOf(w.Other), LookupMinutes: int(w.LookupMinutes)}, nil
}

// Record takes a report of the reader window and answers with the places
// that now hold.
func (s *Service) Record(ctx context.Context, bookID int64, r Report) (Places, error) {
	b, err := s.book(ctx, bookID)
	if err != nil {
		return Places{}, err
	}
	if err := r.check(); err != nil {
		return Places{}, err
	}
	if err := s.Kobo.WebReading(ctx, b, kobo.WebReport{Session: r.Session, At: r.At, File: r.File, Span: r.Span,
		Share: float64(r.Page-1) / float64(r.Pages), Seconds: int64(r.Seconds), Lookup: r.Lookup,
		LookupSeconds: int64(r.LookupSeconds), Finished: r.Finished}); err != nil {
		return Places{}, err
	}
	return s.Where(ctx, bookID)
}

// check refuses what a reader window cannot have seen.
func (r Report) check() error {
	why := ""
	switch {
	case len(r.Session) < 8 || len(r.Session) > 64:
		why = "session must have 8 to 64 characters"
	case r.At.IsZero():
		why = "at is missing"
	case r.File == "":
		why = "file is missing"
	case r.Span != "" && !span.MatchString(r.Span):
		why = fmt.Sprintf("%q is no sentence", r.Span)
	case r.Page < 1 || r.Pages < r.Page:
		why = "page must be from 1 to pages"
	case r.Seconds < 0 || r.LookupSeconds < 0:
		why = "seconds cannot be negative"
	default:
		return nil
	}
	return fmt.Errorf("%w: %s", readertype.ErrInvalid, why)
}

// Choose keeps one of the two places shown: keepOther takes the other one.
// otherAt is the other place's time as it was shown; if it is not that any
// more, it is ErrConflict.
func (s *Service) Choose(ctx context.Context, bookID int64, keepOther bool, otherAt time.Time) (Places, error) {
	b, err := s.book(ctx, bookID)
	if err != nil {
		return Places{}, err
	}
	if err := s.Kobo.KeepPlace(ctx, b, keepOther, otherAt); err != nil {
		return Places{}, err
	}
	return s.Where(ctx, bookID)
}

// book is a book the reader can open: one with a KEPUB.
func (s *Service) book(ctx context.Context, id int64) (*store.BookMeta, error) {
	books, err := s.Store.LoadBookMeta(ctx, []int64{id})
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, fmt.Errorf("%w: no book %d", readertype.ErrNotFound, id)
	}
	if _, ok := books[0].Files["kepub"]; !ok {
		return nil, fmt.Errorf("%w: book %d has no KEPUB", readertype.ErrNotFound, id)
	}
	return books[0], nil
}

func placeOf(p *kobo.WebPlace) *Place {
	if p == nil {
		return nil
	}
	from := SourceKobo
	if p.Web {
		from = SourceWeb
	}
	return &Place{File: p.File, Span: p.Span, Share: p.Share, Percent: p.Percent, At: p.At, From: from}
}
