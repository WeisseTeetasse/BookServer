package highlights

// Highlights in the web reader (feat/reader): the book's own, with their
// place in the text, and new ones made there.
//
// A highlight made there is kept as a Kobo would send it (kobo_json), so that
// it can go to the Kobo (tokobo.go). A Kobo's list that lacks it says nothing
// about it (ReplaceFromKobo).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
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

const readerCols = `SELECT id, book_id, kind, source, text, note, chapter_title, position, created_at, kobo_json FROM annotations`

// storedHighlight is a row of annotations on its way to the reader.
type storedHighlight struct {
	ReaderHighlight
	bookID int64
	json   string // the Kobo's shape, with the spots
}

func scanStored(sc interface{ Scan(...any) error }) (storedHighlight, error) {
	var h storedHighlight
	err := sc.Scan(&h.ID, &h.bookID, &h.Kind, &h.Source, &h.Text, &h.Note, &h.ChapterTitle, &h.Position, &h.CreatedAt, &h.json)
	return h, err
}

// spots is where the Kobo's shape says the highlight is.
func (h storedHighlight) spots() (file string, start, end readertype.Spot) {
	var a struct {
		Location struct {
			Span struct {
				ChapterFilename string `json:"chapterFilename"`
				StartPath       string `json:"startPath"`
				StartChar       int    `json:"startChar"`
				EndPath         string `json:"endPath"`
				EndChar         int    `json:"endChar"`
			} `json:"span"`
		} `json:"location"`
	}
	_ = json.Unmarshal([]byte(h.json), &a)
	sp := a.Location.Span
	file = sp.ChapterFilename
	if file == "" {
		file, _, _ = strings.Cut(sp.StartPath, "#")
	}
	return file, readertype.Spot{Span: spanID(sp.StartPath), Char: sp.StartChar},
		readertype.Spot{Span: spanID(sp.EndPath), Char: sp.EndChar}
}

// shown is the highlight with its place in the book's text.
func (h storedHighlight) shown(p *placer) ReaderHighlight {
	file, start, end := h.spots()
	out := h.ReaderHighlight
	out.Range = p.find(file, start, end, h.Text)
	return out
}

// ReaderList is the book's highlights and notes in reading order (no
// bookmarks, nothing deleted).
func (s *Service) ReaderList(ctx context.Context, bookID int64) ([]ReaderHighlight, error) {
	var found bool
	if err := s.Store.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM books WHERE id = ?)`, bookID).Scan(&found); err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("%w: no book %d", readertype.ErrNotFound, bookID)
	}
	rows, err := s.Store.R.QueryContext(ctx, readerCols+` WHERE book_id = ? AND deleted_at IS NULL AND kind != 'bookmark'
		ORDER BY COALESCE(position, chapter_progress, 0), id`, bookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var stored []storedHighlight
	for rows.Next() {
		h, err := scanStored(rows)
		if err != nil {
			return nil, err
		}
		stored = append(stored, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ReaderHighlight, len(stored))
	if len(stored) == 0 {
		return out, nil // no need to open the book
	}
	p := s.placer(ctx, bookID)
	defer p.close()
	for i, h := range stored {
		out[i] = h.shown(p)
	}
	return out, nil
}

// CreateWeb saves a highlight made in the reader.
//
// It never turns one away because its text cannot be found: the reader may
// send it late, after the book's file was replaced, and the words are what
// the owner wants kept.
func (s *Service) CreateWeb(ctx context.Context, bookID int64, h NewWebHighlight) (ReaderHighlight, error) {
	none := ReaderHighlight{}
	id := strings.ToLower(strings.TrimSpace(h.ID))
	text := strings.TrimSpace(h.Text)
	switch {
	case id == "" || text == "":
		return none, fmt.Errorf("%w: a highlight needs an id and its words", readertype.ErrInvalid)
	case !validRange(h.Range):
		return none, fmt.Errorf("%w: not a stretch of text", readertype.ErrInvalid)
	}
	var found bool
	if err := s.Store.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM book_files WHERE book_id = ? AND format = 'kepub')`, bookID).
		Scan(&found); err != nil {
		return none, err
	}
	if !found {
		return none, fmt.Errorf("%w: book %d has no KEPUB", readertype.ErrNotFound, bookID)
	}
	p := s.placer(ctx, bookID)
	defer p.close()
	if old, err := s.sentBefore(ctx, bookID, id, p); old != nil || err != nil {
		if err != nil {
			return none, err
		}
		return *old, nil
	}

	file, start, end := h.Range.File, h.Range.Start, h.Range.End
	if r := p.find(file, start, end, text); r != nil {
		file, start, end = r.File, r.Start, r.End
	} else if p.ix != nil {
		if f := p.ix.match(file); f != "" {
			file = f
		}
	}
	var progress *float64
	if p.ix != nil && p.ix.length[file] > 0 {
		if at, ok := p.ix.ids[file+"#"+start.Span]; ok {
			share := clamp01(float64(at-p.ix.start[file]+start.Char) / float64(p.ix.length[file]))
			progress = &share
		}
	}
	loc := p.ix.locate(file, start.Span, start.Char, progress, p.pages)

	now := s.now().UTC().Truncate(time.Second) // as fine as the Kobo's times are
	note := cleanNote(h.Note)
	kind := "highlight"
	if note != nil {
		kind = "note"
	}
	title := loc.Chapter
	if title == "" {
		title = file // as a Kobo names a file its contents do not list
	}
	span := map[string]any{
		"chapterFilename": file, "chapterTitle": title,
		"startPath": koboPath(start.Span), "startChar": start.Char,
		"endPath": koboPath(end.Span), "endChar": end.Char,
	}
	if progress != nil {
		span["chapterProgress"] = *progress
	}
	obj := map[string]any{
		"id": id, "type": kind, "highlightedText": text, "clientLastModifiedUtc": now.Format(koboTime),
		"location": map[string]any{"span": span},
	}
	if note != nil {
		obj["noteText"] = *note
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return none, err
	}
	var pageLabel, pageSource any
	if loc.PageLabel != "" {
		pageLabel, pageSource = loc.PageLabel, loc.PageSource
	}
	res, err := s.Store.W.ExecContext(ctx, `INSERT INTO annotations (kobo_id, book_id, source, kind, text, note, chapter_title,
		chapter_file, chapter_progress, position, page_label, page_source, kobo_json, kobo_modified_at, created_at, updated_at)
		VALUES (?, ?, 'web', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (kobo_id) DO NOTHING`,
		id, bookID, kind, text, note, nullStr(loc.Chapter), file, progress, loc.Position, pageLabel, pageSource,
		string(raw), now, now, now)
	if err != nil {
		return none, err
	}
	out, err := s.sentBefore(ctx, bookID, id, p)
	if err != nil {
		return none, err
	}
	if out == nil {
		return none, errors.New("the highlight was not saved")
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.changed(bookID)
	}
	return *out, nil
}

// sentBefore is the highlight with that id as it is now (also when it was
// deleted since: sending it again does not bring it back), or nil.
func (s *Service) sentBefore(ctx context.Context, bookID int64, id string, p *placer) (*ReaderHighlight, error) {
	h, err := scanStored(s.Store.R.QueryRowContext(ctx, readerCols+` WHERE kobo_id = ?`, id))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, err
	case h.bookID != bookID:
		return nil, fmt.Errorf("%w: that id belongs to a highlight of another book", readertype.ErrInvalid)
	}
	out := h.shown(p)
	return &out, nil
}

// SetWebNote changes the note of a web highlight; nil or "" removes it. A
// Kobo's highlight is ErrConflict.
func (s *Service) SetWebNote(ctx context.Context, bookID, highlightID int64, note *string) (ReaderHighlight, error) {
	none := ReaderHighlight{}
	note = cleanNote(note)
	tx, err := s.Store.W.BeginTx(ctx, nil)
	if err != nil {
		return none, err
	}
	defer tx.Rollback()
	h, err := scanStored(tx.QueryRowContext(ctx, readerCols+` WHERE id = ? AND book_id = ? AND deleted_at IS NULL AND kind != 'bookmark'`,
		highlightID, bookID))
	if errors.Is(err, sql.ErrNoRows) {
		return none, fmt.Errorf("%w: book %d has no highlight %d", readertype.ErrNotFound, bookID, highlightID)
	}
	if err != nil {
		return none, err
	}
	if h.Source != "web" {
		return none, fmt.Errorf("%w: its note was made on the Kobo and changes only there", readertype.ErrConflict)
	}
	changed := !sameText(h.Note, note)
	if changed {
		var obj map[string]any
		if err := json.Unmarshal([]byte(h.json), &obj); err != nil {
			return none, fmt.Errorf("highlight %d: %w", highlightID, err)
		}
		now := s.now().UTC().Truncate(time.Second)
		h.Note, h.Kind = note, "highlight"
		delete(obj, "noteText")
		if note != nil {
			h.Kind, obj["noteText"] = "note", *note
		}
		obj["type"], obj["clientLastModifiedUtc"] = h.Kind, now.Format(koboTime)
		raw, err := json.Marshal(obj)
		if err != nil {
			return none, err
		}
		h.json = string(raw)
		if _, err := tx.ExecContext(ctx, `UPDATE annotations SET kind = ?, note = ?, kobo_json = ?, kobo_modified_at = ?, updated_at = ?
			WHERE id = ?`, h.Kind, h.Note, h.json, now, now, highlightID); err != nil {
			return none, err
		}
		if err := tryAgain(ctx, tx, highlightID); err != nil {
			return none, err
		}
	}
	if err := tx.Commit(); err != nil {
		return none, err
	}
	if changed {
		s.changed(bookID)
	}
	p := s.placer(ctx, bookID)
	defer p.close()
	return h.shown(p), nil
}

// koboTime is how a Kobo writes times.
const koboTime = "2006-01-02T15:04:05Z"

// koboPath names a sentence as the Kobo does: span#kobo\.35\.1
func koboPath(span string) string {
	return "span#" + strings.ReplaceAll(span, ".", `\.`)
}

// validRange: two sentences of one chapter, the end after the start.
func validRange(r readertype.Range) bool {
	p1, s1, ok1 := spanNumbers(r.Start.Span)
	p2, s2, ok2 := spanNumbers(r.End.Span)
	if r.File == "" || !ok1 || !ok2 || r.Start.Char < 0 || r.End.Char < 0 {
		return false
	}
	if p1 != p2 {
		return p1 < p2
	}
	if s1 != s2 {
		return s1 < s2
	}
	return r.Start.Char < r.End.Char
}

// cleanNote trims a note; an empty one is none.
func cleanNote(n *string) *string {
	if n == nil {
		return nil
	}
	t := strings.TrimSpace(*n)
	if t == "" {
		return nil
	}
	return &t
}

func sameText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
