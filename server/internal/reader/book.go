package reader

import (
	"context"

	"bookserver/internal/readertype"
)

// Book is a book as the reader opens it: its KEPUB.
type Book struct {
	Title string
	// SHA is the KEPUB's checksum; it is part of every file address.
	SHA      string
	Chapters []Chapter // the reading order
	Contents []Entry
}

// Chapter is one file of the reading order.
type Chapter struct {
	File      string // path in the book file
	MediaType string
	Size      int64 // unpacked bytes
	// Start is where the chapter begins and Share how much of the book it is,
	// both 0 to 1.
	Start, Share float64
}

// Entry is one line of the table of contents.
type Entry struct {
	Title string
	Depth int    // 0 for the outermost level
	File  string // "" for a heading without a target
	ID    string // anchor in that chapter, may be ""
}

// Book reads a book's chapters and table of contents.
func (s *Service) Book(ctx context.Context, bookID int64) (*Book, error) {
	return nil, readertype.ErrNotBuilt
}

// Find is where the match-th match (from 0) of q in the chapter is; without
// such a match, the first one there.
func (s *Service) Find(ctx context.Context, bookID int64, q, file string, match int) (readertype.Range, error) {
	return readertype.Range{}, readertype.ErrNotBuilt
}
