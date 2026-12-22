// Package readertype holds what the web reader's packages share: a place in
// a chapter's text, and the errors the API turns into answers.
package readertype

import "errors"

// Spot is a point in a chapter: a KEPUB sentence span and an offset in its
// text, in UTF-16 units.
type Spot struct {
	Span string // "kobo.29.5"
	Char int
}

// Range is a stretch of text in one chapter; End.Char is the first character
// after it. File is the chapter's path in the book file.
type Range struct {
	File       string
	Start, End Spot
}

// Errors the API answers with a status of their own. Wrap them to say what
// happened: fmt.Errorf("%w: book %d has no KEPUB", ErrNotFound, id).
var (
	ErrNotBuilt = errors.New("not built yet") // 501, only while the reader is being built
	ErrNotFound = errors.New("not found")     // 404
	ErrInvalid  = errors.New("invalid")       // 400
	ErrConflict = errors.New("conflict")      // 409
)
