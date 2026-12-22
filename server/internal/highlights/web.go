package highlights

// Highlights in the web reader (feat/reader): the book's own, with their
// place in the text, and new ones made there.

import (
	"context"
	"time"

	"bookserver/internal/readertype"
)

// ReaderHighlight is a highlight or note as the reader shows it.
type ReaderHighlight struct {
	ID     int64
	Kind   string            // highlight | note
	Source string            // kobo | web
	Range  *readertype.Range // nil when the text cannot be placed
	Text   string
	Note   *string

	ChapterTitle *string
	Position     *float64 // 0..1 through the book
	CreatedAt    time.Time
}

// NewWebHighlight is a highlight made in the reader. The reader makes ID (a
// UUID), so sending it twice creates one.
type NewWebHighlight struct {
	ID    string
	Range readertype.Range
	Text  string
	Note  *string
}

// ReaderList is the book's highlights and notes in reading order (no
// bookmarks, nothing deleted).
func (s *Service) ReaderList(ctx context.Context, bookID int64) ([]ReaderHighlight, error) {
	return nil, readertype.ErrNotBuilt
}

// CreateWeb saves a highlight made in the reader.
func (s *Service) CreateWeb(ctx context.Context, bookID int64, h NewWebHighlight) (ReaderHighlight, error) {
	return ReaderHighlight{}, readertype.ErrNotBuilt
}

// SetWebNote changes the note of a web highlight; nil or "" removes it. A
// Kobo's highlight is ErrConflict.
func (s *Service) SetWebNote(ctx context.Context, bookID, highlightID int64, note *string) (ReaderHighlight, error) {
	return ReaderHighlight{}, readertype.ErrNotBuilt
}
