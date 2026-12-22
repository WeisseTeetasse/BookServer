package reader

import (
	"context"
	"time"

	"bookserver/internal/readertype"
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

// Where is the place to read on from.
func (s *Service) Where(ctx context.Context, bookID int64) (Places, error) {
	return Places{}, readertype.ErrNotBuilt
}

// Record takes a report of the reader window and answers with the places
// that now hold.
func (s *Service) Record(ctx context.Context, bookID int64, r Report) (Places, error) {
	return Places{}, readertype.ErrNotBuilt
}

// Choose keeps one of the two places shown: keepOther takes the other one.
// otherAt is the other place's time as it was shown; if it is not that any
// more, it is ErrConflict.
func (s *Service) Choose(ctx context.Context, bookID int64, keepOther bool, otherAt time.Time) (Places, error) {
	return Places{}, readertype.ErrNotBuilt
}
