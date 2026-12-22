package reader

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"

	"bookserver/internal/content"
	"bookserver/internal/epub"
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

// maxChapter keeps a broken book from eating the server's memory.
const maxChapter = 16 << 20

// kepubFile is a book's KEPUB as it is now.
type kepubFile struct {
	title, sha, path string // path: on disk
}

func (s *Service) kepubOf(ctx context.Context, bookID int64) (kepubFile, error) {
	var k kepubFile
	var rel string
	err := s.Store.R.QueryRowContext(ctx, `SELECT b.title, f.sha256, f.path FROM books b
		JOIN book_files f ON f.book_id = b.id AND f.format = 'kepub' WHERE b.id = ?`, bookID).Scan(&k.title, &k.sha, &rel)
	if errors.Is(err, sql.ErrNoRows) {
		return k, fmt.Errorf("%w: book %d has no KEPUB", readertype.ErrNotFound, bookID)
	}
	if err != nil {
		return k, err
	}
	k.path = filepath.Join(s.Paths.Root, rel)
	return k, nil
}

// open gets a book's KEPUB from the open books. The caller releases it.
func (s *Service) open(ctx context.Context, bookID int64) (kepubFile, *epub.Book, func(), error) {
	for try := 0; ; try++ {
		k, err := s.kepubOf(ctx, bookID)
		if err != nil {
			return k, nil, nil, err
		}
		b, release, err := s.files.books().Get(k.path)
		if err == nil {
			return k, b, release, nil
		}
		// A conversion can put a new KEPUB in place and delete this one in
		// between: look once more.
		if !errors.Is(err, fs.ErrNotExist) {
			return k, nil, nil, fmt.Errorf("open the KEPUB of book %d: %w", bookID, err)
		}
		if try > 0 {
			return k, nil, nil, fmt.Errorf("%w: the KEPUB of book %d is missing", readertype.ErrNotFound, bookID)
		}
	}
}

// Book reads a book's chapters and table of contents.
func (s *Service) Book(ctx context.Context, bookID int64) (*Book, error) {
	k, b, release, err := s.open(ctx, bookID)
	if err != nil {
		return nil, err
	}
	defer release()
	out := &Book{Title: k.title, SHA: k.sha, Chapters: []Chapter{}, Contents: []Entry{}}
	chapter := map[string]bool{}
	for _, c := range b.Chapters() {
		chapter[c.File] = true
		out.Chapters = append(out.Chapters, Chapter{File: c.File, MediaType: c.MediaType, Size: c.Size, Start: c.Start, Share: c.Share})
	}
	for _, e := range b.Contents() {
		line := Entry{Title: e.Label, Depth: e.Depth}
		// The reader can only go to a chapter: any other target makes the
		// line a heading.
		if chapter[e.File] {
			line.File, line.ID = e.File, e.ID
		}
		out.Contents = append(out.Contents, line)
	}
	return out, nil
}

// Find is where the match-th match (from 0) of q in the chapter is; without
// such a match, the first one there.
func (s *Service) Find(ctx context.Context, bookID int64, q, file string, match int) (readertype.Range, error) {
	none := readertype.Range{}
	query := content.ParseQuery(q)
	if len(query.Phrases) == 0 {
		return none, fmt.Errorf("%w: nothing to look for", readertype.ErrInvalid)
	}
	if s.Settle != nil {
		var err error
		if query, err = s.Settle(ctx, query); err != nil {
			return none, err
		}
	}
	_, b, release, err := s.open(ctx, bookID)
	if err != nil {
		return none, err
	}
	defer release()
	for _, c := range b.Chapters() {
		if c.File != file {
			continue
		}
		data, err := chapterData(b, file)
		if err != nil {
			return none, fmt.Errorf("read %s of book %d: %w", file, bookID, err)
		}
		r, ok := content.FindPassage(data, query, match)
		if !ok {
			return none, fmt.Errorf("%w: %q is not in that chapter", readertype.ErrNotFound, q)
		}
		r.File = file
		return r, nil
	}
	return none, fmt.Errorf("%w: book %d has no chapter %q", readertype.ErrNotFound, bookID, file)
}

func chapterData(b *epub.Book, file string) ([]byte, error) {
	e, ok := b.Entry(file)
	if !ok || e.Size > maxChapter {
		return nil, fmt.Errorf("%w: %s cannot be read", readertype.ErrNotFound, file)
	}
	rc, err := e.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, maxChapter))
}
