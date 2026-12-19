// Package highlights keeps the highlights, notes and bookmarks made on a
// Kobo (feat/highlights).
//
// Rules (decided by the user, 2026-12-16):
//   - They come only from the Kobo, never go back to it (one way). Notes can
//     be starred and deleted here; that never changes the Kobo.
//   - Deleted on the Kobo: deleted here too, into a trash kept 30 days.
//   - Page numbers: the printed page when the book has a page list, else an
//     estimate from the page count, else none (chapter and percent).
//   - Hardcover: nothing by default; a setting sends highlights as quotes
//     to the book's Hardcover reading journal (starred ones or all), and any
//     single one can be sent or taken off by hand (feat/highlight-send).
//   - Bookmarks show only on the book page.
package highlights

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/store"
)

// TrashDays is how long deleted highlights can be restored.
const TrashDays = 30

var ErrNotFound = errors.New("not found")

// Service owns the annotations table.
type Service struct {
	Store *store.Store
	Paths config.Paths
	// Changed tells UIs which books' highlights changed. May be nil.
	Changed func(bookIDs []int64)
	// Quotes sends quotes to Hardcover. May be nil.
	Quotes QuoteSink
	// Now and Loc (the widget's local day) default to time.Now and
	// time.Local; tests set them.
	Now func() time.Time
	Loc *time.Location

	mu    sync.Mutex
	cache map[int64]cachedIndex // book id -> located book file
	wake  chan struct{}

	quoteLocks sync.Map // highlight id -> *sync.Mutex (quotes.go)
}

type cachedIndex struct {
	sha string
	ix  *bookIndex
}

// ---- what the Kobo sends ----

// KoboAnnotation is the part of a Kobo annotation the server reads; the
// whole object is kept as it came.
type KoboAnnotation struct {
	ID              string  `json:"id"`
	Type            string  `json:"type"` // highlight | note | dogear (any case)
	HighlightedText string  `json:"highlightedText"`
	NoteText        *string `json:"noteText"`
	HighlightColor  any     `json:"highlightColor"`
	ChapterTitle    string  `json:"chapterTitle"`
	Location        struct {
		Span struct {
			ChapterFilename string   `json:"chapterFilename"`
			ChapterProgress *float64 `json:"chapterProgress"`
			ChapterTitle    string   `json:"chapterTitle"`
			StartPath       string   `json:"startPath"`
			StartChar       int      `json:"startChar"`
		} `json:"span"`
	} `json:"location"`
	ClientLastModifiedUtc string `json:"clientLastModifiedUtc"`
}

func (a KoboAnnotation) kind() string {
	switch strings.ToLower(a.Type) {
	case "dogear", "bookmark":
		return "bookmark"
	case "note":
		return "note"
	}
	if a.NoteText != nil && strings.TrimSpace(*a.NoteText) != "" {
		return "note"
	}
	return "highlight"
}

func (a KoboAnnotation) modified() time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.9999999", "2006-01-02T15:04:05Z", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, a.ClientLastModifiedUtc); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func (a KoboAnnotation) color() string {
	switch v := a.HighlightColor.(type) {
	case string:
		return strings.ToLower(v)
	case float64:
		return fmt.Sprintf("%d", int(v))
	}
	return ""
}

// ---- writing ----

// FromKobo stores annotations a Kobo sent for one of our books (new or
// changed). An older copy than the one stored is ignored. createdAt, when
// set, is when the Kobo made them (imports).
func (s *Service) FromKobo(ctx context.Context, deviceID int64, bookID int64, raws []json.RawMessage) (int, error) {
	return s.upsert(ctx, deviceID, bookID, raws, nil, false)
}

// ReplaceFromKobo stores the complete set of a book's annotations as the
// Kobo cloud has them: anything from the Kobo that is missing is deleted
// (into the trash).
func (s *Service) ReplaceFromKobo(ctx context.Context, deviceID int64, bookID int64, raws []json.RawMessage) (int, error) {
	return s.upsert(ctx, deviceID, bookID, raws, nil, true)
}

// ImportFromKobo stores annotations read from a Kobo's database; created
// gives each one's creation time (by Kobo id).
func (s *Service) ImportFromKobo(ctx context.Context, bookID int64, raws []json.RawMessage, created map[string]time.Time) (int, error) {
	return s.upsert(ctx, 0, bookID, raws, created, false)
}

func (s *Service) upsert(ctx context.Context, deviceID, bookID int64, raws []json.RawMessage, created map[string]time.Time, replace bool) (int, error) {
	ix, pages := s.index(ctx, bookID)
	now := time.Now().UTC()
	tx, err := s.Store.W.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var dev any
	if deviceID > 0 {
		dev = deviceID
	}
	changed := 0
	seen := map[string]bool{}
	for _, raw := range raws {
		var a KoboAnnotation
		if err := json.Unmarshal(raw, &a); err != nil || a.ID == "" {
			slog.Warn("A Kobo sent an annotation BookServer could not read; it was skipped", "code", "HIL-201", "book", bookID)
			continue
		}
		seen[a.ID] = true
		mod := a.modified()
		if mod.IsZero() {
			mod = now
		}
		var (
			id        int64
			oldBook   int64
			oldMod    time.Time
			deletedBy sql.NullString
		)
		err := tx.QueryRowContext(ctx, `SELECT id, book_id, kobo_modified_at, deleted_by FROM annotations WHERE kobo_id = ?`, a.ID).
			Scan(&id, &oldBook, &oldMod, &deletedBy)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		if exists && mod.Before(oldMod) {
			continue // we have a newer copy
		}
		if exists && mod.Equal(oldMod) && deletedBy.String != "kobo" {
			continue // the same copy again
		}
		chapter := a.ChapterTitle
		if chapter == "" {
			chapter = a.Location.Span.ChapterTitle
		}
		sp := a.Location.Span
		loc := ix.locate(sp.ChapterFilename, spanID(sp.StartPath), sp.StartChar, sp.ChapterProgress, pages)
		if a.kind() == "bookmark" && sp.ChapterFilename == "" {
			// Bookmarks carry the file in the path: "OEBPS/ch.html#kobo.1.1".
			file, _, _ := strings.Cut(sp.StartPath, "#")
			loc = ix.locate(file, spanID(sp.StartPath), 0, sp.ChapterProgress, pages)
			if sp.ChapterFilename == "" {
				sp.ChapterFilename = file
			}
		}
		var note any
		if a.NoteText != nil && strings.TrimSpace(*a.NoteText) != "" {
			note = strings.TrimSpace(*a.NoteText)
		}
		var pageLabel, pageSource any
		if loc.PageLabel != "" {
			pageLabel, pageSource = loc.PageLabel, loc.PageSource
		}
		if exists {
			// Deleted here: stays deleted here, but keeps the Kobo's latest copy.
			_, err = tx.ExecContext(ctx, `UPDATE annotations SET book_id = ?, device_id = COALESCE(?, device_id), kind = ?, text = ?, note = ?,
				color = ?, chapter_title = ?, chapter_file = ?, chapter_progress = ?, position = ?, page_label = ?, page_source = ?,
				kobo_json = ?, kobo_modified_at = ?, updated_at = ?,
				deleted_at = CASE WHEN deleted_by = 'kobo' THEN NULL ELSE deleted_at END,
				deleted_by = CASE WHEN deleted_by = 'kobo' THEN NULL ELSE deleted_by END
				WHERE id = ?`,
				bookID, dev, a.kind(), strings.TrimSpace(a.HighlightedText), note, nullStr(a.color()), nullStr(chapter),
				nullStr(sp.ChapterFilename), sp.ChapterProgress, loc.Position, pageLabel, pageSource,
				string(raw), mod, now, id)
		} else {
			c := now
			if t, ok := created[a.ID]; ok && !t.IsZero() {
				c = t
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO annotations (kobo_id, book_id, device_id, kind, text, note, color, chapter_title,
				chapter_file, chapter_progress, position, page_label, page_source, kobo_json, kobo_modified_at, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				a.ID, bookID, dev, a.kind(), strings.TrimSpace(a.HighlightedText), note, nullStr(a.color()), nullStr(chapter),
				nullStr(sp.ChapterFilename), sp.ChapterProgress, loc.Position, pageLabel, pageSource, string(raw), mod, c, now)
		}
		if err != nil {
			return 0, err
		}
		changed++
	}
	if replace {
		rows, err := tx.QueryContext(ctx, `SELECT kobo_id FROM annotations WHERE book_id = ? AND deleted_at IS NULL`, bookID)
		if err != nil {
			return 0, err
		}
		var gone []string
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				rows.Close()
				return 0, err
			}
			if !seen[k] {
				gone = append(gone, k)
			}
		}
		rows.Close()
		n, err := deleteOnKobo(ctx, tx, bookID, gone, now)
		if err != nil {
			return 0, err
		}
		changed += n
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if changed > 0 {
		s.changed(bookID)
	}
	return changed, nil
}

// DeletedOnKobo moves annotations the Kobo deleted into the trash.
func (s *Service) DeletedOnKobo(ctx context.Context, bookID int64, koboIDs []string) (int, error) {
	tx, err := s.Store.W.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n, err := deleteOnKobo(ctx, tx, bookID, koboIDs, time.Now().UTC())
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if n > 0 {
		s.changed(bookID)
	}
	return n, nil
}

func deleteOnKobo(ctx context.Context, tx *sql.Tx, bookID int64, ids []string, now time.Time) (int, error) {
	n := 0
	for _, k := range ids {
		res, err := tx.ExecContext(ctx, `UPDATE annotations SET deleted_at = ?, deleted_by = 'kobo', updated_at = ?
			WHERE kobo_id = ? AND (deleted_by IS NULL OR deleted_by = 'user')`, now, now, k)
		if err != nil {
			return n, err
		}
		c, _ := res.RowsAffected()
		n += int(c)
	}
	return n, nil
}

// ---- what a Kobo gets back ----

// KoboSet is a book's annotations as the Kobos sent them (all but the ones
// deleted on a Kobo), and their ETag.
func (s *Service) KoboSet(ctx context.Context, bookID int64) ([]json.RawMessage, string, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT kobo_json FROM annotations
		WHERE book_id = ? AND (deleted_by IS NULL OR deleted_by = 'user') ORDER BY kobo_id`, bookID)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	h := sha256.New()
	for rows.Next() {
		var j string
		if err := rows.Scan(&j); err != nil {
			return nil, "", err
		}
		out = append(out, json.RawMessage(j))
		h.Write([]byte(j))
		h.Write([]byte{0})
	}
	return out, `W/"bs-` + hex.EncodeToString(h.Sum(nil))[:24] + `"`, rows.Err()
}

// ---- page numbers ----

// index reads (or reuses) the book's KEPUB (or EPUB) to locate
// annotations, and returns the page count for estimates.
func (s *Service) index(ctx context.Context, bookID int64) (*bookIndex, int) {
	var pages sql.NullInt64
	_ = s.Store.R.QueryRowContext(ctx, `SELECT COALESCE(b.page_count, (SELECT u.edition_pages FROM hc_user_books u WHERE u.hc_book_id = b.hardcover_id),
		(SELECT h.pages FROM hc_books h WHERE h.id = b.hardcover_id)) FROM books b WHERE b.id = ?`, bookID).Scan(&pages)
	var p, sha string
	err := s.Store.R.QueryRowContext(ctx, `SELECT path, sha256 FROM book_files WHERE book_id = ? ORDER BY format = 'kepub' DESC LIMIT 1`, bookID).Scan(&p, &sha)
	if err != nil {
		return nil, int(pages.Int64)
	}
	s.mu.Lock()
	if c, ok := s.cache[bookID]; ok && c.sha == sha {
		s.mu.Unlock()
		return c.ix, int(pages.Int64)
	}
	s.mu.Unlock()
	ix, err := indexBook(filepath.Join(s.Paths.Root, p))
	if err != nil {
		slog.Warn("Could not read a book to work out highlight page numbers", "code", "HIL-202", "book", bookID, "err", err)
		return nil, int(pages.Int64)
	}
	s.mu.Lock()
	if s.cache == nil || len(s.cache) > 16 {
		s.cache = map[int64]cachedIndex{}
	}
	s.cache[bookID] = cachedIndex{sha: sha, ix: ix}
	s.mu.Unlock()
	return ix, int(pages.Int64)
}

// Relocate works out positions and pages again (after a book's file or
// page count changed).
func (s *Service) Relocate(ctx context.Context, bookID int64) error {
	ix, pages := s.index(ctx, bookID)
	rows, err := s.Store.R.QueryContext(ctx, `SELECT id, kobo_json FROM annotations WHERE book_id = ?`, bookID)
	if err != nil {
		return err
	}
	type upd struct {
		id  int64
		loc Location
	}
	var ups []upd
	for rows.Next() {
		var id int64
		var j string
		if err := rows.Scan(&id, &j); err != nil {
			rows.Close()
			return err
		}
		var a KoboAnnotation
		_ = json.Unmarshal([]byte(j), &a)
		sp := a.Location.Span
		file := sp.ChapterFilename
		if file == "" {
			file, _, _ = strings.Cut(sp.StartPath, "#")
		}
		ups = append(ups, upd{id, ix.locate(file, spanID(sp.StartPath), sp.StartChar, sp.ChapterProgress, pages)})
	}
	rows.Close()
	for _, u := range ups {
		var label, src any
		if u.loc.PageLabel != "" {
			label, src = u.loc.PageLabel, u.loc.PageSource
		}
		if _, err := s.Store.W.ExecContext(ctx, `UPDATE annotations SET position = ?, page_label = ?, page_source = ? WHERE id = ?`,
			u.loc.Position, label, src, u.id); err != nil {
			return err
		}
	}
	s.changed(bookID)
	return nil
}

func (s *Service) changed(bookID int64) {
	if s.Changed != nil {
		s.Changed([]int64{bookID})
	}
	s.Wake()
}

// Wake asks the Hardcover loop to look for quotes to send.
func (s *Service) Wake() {
	s.mu.Lock()
	w := s.wake
	s.mu.Unlock()
	if w == nil {
		return
	}
	select {
	case w <- struct{}{}:
	default:
	}
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
