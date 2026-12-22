// Package highlights keeps the highlights, notes and bookmarks made on a
// Kobo (feat/highlights) and in the web reader (web.go).
//
// Rules (decided by the user, 2026-12-16):
//   - A Kobo's go one way: they are never changed on it from here. Notes can
//     be starred and deleted here; that never changes the Kobo.
//   - Web highlights can go to the Kobo (tokobo.go; off by default).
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
	return s.upsert(ctx, deviceID, bookID, raws, nil, addSent)
}

// MergeFromKobo stores a list from the Kobo cloud that a Kobo's own upload
// may have overtaken: made before the upload, kept after it. It adds and
// updates (the newer copy wins), but what is missing in it is not deleted,
// and what a Kobo deleted stays deleted.
func (s *Service) MergeFromKobo(ctx context.Context, deviceID int64, bookID int64, raws []json.RawMessage) (int, error) {
	return s.upsert(ctx, deviceID, bookID, raws, nil, addListed)
}

// PartFromKobo stores one page of a longer list from the Kobo cloud: like
// ReplaceFromKobo, but what is missing in it says nothing.
func (s *Service) PartFromKobo(ctx context.Context, deviceID int64, bookID int64, raws []json.RawMessage) (int, error) {
	return s.upsert(ctx, deviceID, bookID, raws, nil, addPart)
}

// ReplaceFromKobo stores the complete set of a book's annotations as the
// Kobo cloud has them: a highlight a Kobo synced that is missing now is
// deleted (into the trash). Three things stay, as the cloud's silence about
// them is no deletion (owner, 2026-12-19):
//   - highlights no Kobo ever synced (imported from a KoboReader.sqlite,
//     device_id NULL): the cloud never had them. Once a Kobo or its cloud
//     sends one, even unchanged, it counts as synced;
//   - highlights deleted on a Kobo and restored here (restored = 1), until a
//     Kobo or its cloud sends them again;
//   - everything, when the cloud has nothing at all for the book, as after a
//     factory reset or for a book it does not know. Deleting the last
//     highlight on a Kobo still arrives, by its id (DeletedOnKobo).
//   - one the Kobo sent that the cloud has not confirmed (pending.go);
//   - highlights made in the web reader, also after a Kobo has sent one back:
//     only a deletion by id takes one away (DeletedOnKobo).
func (s *Service) ReplaceFromKobo(ctx context.Context, deviceID int64, bookID int64, raws []json.RawMessage) (int, error) {
	return s.upsert(ctx, deviceID, bookID, raws, nil, replaceAll)
}

// ImportFromKobo stores annotations read from a Kobo's database; created
// gives each one's creation time (by Kobo id).
func (s *Service) ImportFromKobo(ctx context.Context, bookID int64, raws []json.RawMessage, created map[string]time.Time) (int, error) {
	return s.upsert(ctx, 0, bookID, raws, created, addSent)
}

// How upsert treats what it is given.
type upsertMode int

const (
	addSent    upsertMode = iota // sent just now: also brings back what a Kobo deleted
	addPart                      // a page of a list: see PartFromKobo
	addListed                    // a list that may be out of date: see MergeFromKobo
	replaceAll                   // the complete set: what is missing was deleted
)

func (s *Service) upsert(ctx context.Context, deviceID, bookID int64, raws []json.RawMessage, created map[string]time.Time, mode upsertMode) (int, error) {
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
	var pending map[string]bool // what a list has no say about, see pending.go
	if mode != addSent {
		if pending, err = pendingOf(ctx, tx, bookID); err != nil {
			return 0, err
		}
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
		undated := mod.IsZero()
		if undated && created == nil {
			mod = now
		}
		var (
			id        int64
			oldBook   int64
			oldMod    time.Time
			deletedBy sql.NullString
			oldDev    sql.NullInt64
			restored  bool
			source    string
		)
		err := tx.QueryRowContext(ctx, `SELECT id, book_id, kobo_modified_at, deleted_by, device_id, restored, source FROM annotations WHERE kobo_id = ?`, a.ID).
			Scan(&id, &oldBook, &oldMod, &deletedBy, &oldDev, &restored, &source)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		if removed, waiting := pending[a.ID]; waiting {
			// The complete list confirms it with a copy as new as the one here.
			if removed || mode != replaceAll || undated || !exists || mod.Before(oldMod) {
				continue
			}
			if err := confirmed(ctx, tx, a.ID); err != nil {
				return 0, err
			}
		}
		if mode == addListed && deletedBy.String == "kobo" {
			continue
		}
		if source == "web" && created == nil && mode != addListed {
			skip, err := webCopy(ctx, tx, id, a.noteOf(), mode != addSent)
			if err != nil {
				return 0, err
			}
			if skip {
				continue
			}
		}
		if exists && restored && dev != nil {
			// Back on the Kobo side, whichever copy this is: from now on its
			// absence is a deletion again.
			if _, err := tx.ExecContext(ctx, `UPDATE annotations SET restored = 0 WHERE id = ?`, id); err != nil {
				return 0, err
			}
		}
		if exists && undated && created != nil {
			// An import without a date cannot tell which copy is newer:
			// the one here stays (BS-26). A new one is kept with no date
			// (the zero time), so any dated copy later wins.
			continue
		}
		if exists && mod.Before(oldMod) {
			continue // we have a newer copy
		}
		if exists && mod.Equal(oldMod) && deletedBy.String != "kobo" {
			// The same copy again: nothing to show anew, so neither updated_at
			// nor a change event. But an imported highlight counts as synced
			// from now on, so ReplaceFromKobo sees when it goes missing.
			if dev != nil && !oldDev.Valid {
				if _, err := tx.ExecContext(ctx, `UPDATE annotations SET device_id = ? WHERE id = ?`, dev, id); err != nil {
					return 0, err
				}
			}
			continue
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
		chapter := a.chapterTitle(sp.ChapterFilename, loc)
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
	if mode == replaceAll && len(seen) > 0 {
		for id, removed := range pending {
			if removed && !seen[id] {
				if err := confirmed(ctx, tx, id); err != nil {
					return 0, err
				}
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT kobo_id FROM annotations WHERE book_id = ? AND deleted_at IS NULL AND device_id IS NOT NULL AND restored = 0
			AND source = 'kobo'`, bookID)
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
			if _, waiting := pending[k]; !seen[k] && !waiting {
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
		res, err := tx.ExecContext(ctx, `UPDATE annotations SET deleted_at = ?, deleted_by = 'kobo', restored = 0, updated_at = ?
			WHERE kobo_id = ? AND (deleted_by IS NULL OR deleted_by = 'user')`, now, now, k)
		if err != nil {
			return n, err
		}
		c, _ := res.RowsAffected()
		n += int(c)
		if err := goneFromCloud(ctx, tx, k); err != nil {
			return n, err
		}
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

// bookSource is the book file highlights are located in (the KEPUB, else
// the EPUB) and the page count estimates use.
func (s *Service) bookSource(ctx context.Context, bookID int64) (path, sha string, pages int) {
	var n sql.NullInt64
	_ = s.Store.R.QueryRowContext(ctx, `SELECT COALESCE(b.page_count, (SELECT u.edition_pages FROM hc_user_books u WHERE u.hc_book_id = b.hardcover_id),
		(SELECT h.pages FROM hc_books h WHERE h.id = b.hardcover_id)) FROM books b WHERE b.id = ?`, bookID).Scan(&n)
	_ = s.Store.R.QueryRowContext(ctx, `SELECT path, sha256 FROM book_files WHERE book_id = ? ORDER BY format = 'kepub' DESC LIMIT 1`, bookID).Scan(&path, &sha)
	return path, sha, int(n.Int64)
}

// locatedKey names what positions, pages and chapter titles are worked out
// from. The last part is the version of how: a new one works them all out
// again (2: chapter titles from the table of contents).
func locatedKey(sha string, pages int) string {
	return fmt.Sprintf("%s|%d|2", sha, pages)
}

// index reads (or reuses) the book's KEPUB (or EPUB) to locate
// annotations, and returns the page count for estimates.
func (s *Service) index(ctx context.Context, bookID int64) (*bookIndex, int) {
	ix, pages, _ := s.indexKey(ctx, bookID)
	return ix, pages
}

// indexKey is index, plus the locatedKey of what it read.
func (s *Service) indexKey(ctx context.Context, bookID int64) (*bookIndex, int, string) {
	p, sha, pages := s.bookSource(ctx, bookID)
	key := locatedKey(sha, pages)
	if p == "" {
		return nil, pages, key
	}
	s.mu.Lock()
	if c, ok := s.cache[bookID]; ok && c.sha == sha {
		s.mu.Unlock()
		return c.ix, pages, key
	}
	s.mu.Unlock()
	ix, err := indexBook(filepath.Join(s.Paths.Root, p))
	if err != nil {
		slog.Warn("Could not read a book to work out highlight page numbers", "code", "HIL-202", "book", bookID, "err", err)
		return nil, pages, key
	}
	s.mu.Lock()
	if s.cache == nil || len(s.cache) > 16 {
		s.cache = map[int64]cachedIndex{}
	}
	s.cache[bookID] = cachedIndex{sha: sha, ix: ix}
	s.mu.Unlock()
	return ix, pages, key
}

// errUnreadable: the book has a file, but it cannot be read now.
var errUnreadable = errors.New("the book's file could not be read")

// Relocate works out positions, pages and chapter titles again (after a
// book's file or page count changed). Only highlights whose place changed are written.
// Without a readable file the known places stay: a file missing for a
// moment must not clear them. An unreadable one is tried again later. For a
// book with no file at all only the chapter titles are looked at.
func (s *Service) Relocate(ctx context.Context, bookID int64) error {
	ix, pages, key := s.indexKey(ctx, bookID)
	if ix == nil {
		if _, sha, _ := s.bookSource(ctx, bookID); sha != "" {
			return errUnreadable
		}
	}
	rows, err := s.Store.R.QueryContext(ctx, `SELECT id, kobo_json, position, COALESCE(page_label, ''), COALESCE(page_source, ''), COALESCE(chapter_title, '')
		FROM annotations WHERE book_id = ?`, bookID)
	if err != nil {
		return err
	}
	type upd struct {
		id      int64
		loc     Location
		chapter string
	}
	var ups []upd
	for rows.Next() {
		var id int64
		var j, label, source, oldChapter string
		var pos sql.NullFloat64
		if err := rows.Scan(&id, &j, &pos, &label, &source, &oldChapter); err != nil {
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
		loc := Location{PageLabel: label, PageSource: source}
		if ix != nil {
			loc = ix.locate(file, spanID(sp.StartPath), sp.StartChar, sp.ChapterProgress, pages)
		} else if pos.Valid {
			loc.Position = &pos.Float64
		}
		chapter := a.chapterTitle(file, loc)
		samePos := (loc.Position == nil && !pos.Valid) || (loc.Position != nil && pos.Valid && *loc.Position == pos.Float64)
		if samePos && chapter == oldChapter && loc.PageLabel == label && (loc.PageLabel == "" || loc.PageSource == source) {
			continue
		}
		ups = append(ups, upd{id, loc, chapter})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	tx, err := s.Store.W.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, u := range ups {
		var label, src any
		if u.loc.PageLabel != "" {
			label, src = u.loc.PageLabel, u.loc.PageSource
		}
		if _, err := tx.ExecContext(ctx, `UPDATE annotations SET position = ?, page_label = ?, page_source = ?, chapter_title = ? WHERE id = ?`,
			u.loc.Position, label, src, nullStr(u.chapter), u.id); err != nil {
			return err
		}
	}
	if err := s.markLocated(ctx, tx, bookID, key); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if len(ups) > 0 {
		s.changed(bookID)
	}
	return nil
}

// markLocated notes what the book's highlight places were worked out from.
func (s *Service) markLocated(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, bookID int64, key string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO annotation_locations (book_id, located_key, located_at) VALUES (?, ?, ?)
		ON CONFLICT (book_id) DO UPDATE SET located_key = excluded.located_key, located_at = excluded.located_at`, bookID, key, time.Now().UTC())
	return err
}

// relocateStale works out positions, pages and chapter titles again for every book whose
// file or page count changed since its highlights were located (BS-27).
// It returns how many books it looked at again.
func (s *Service) relocateStale(ctx context.Context) (int, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT DISTINCT a.book_id, COALESCE(l.located_key, '') FROM annotations a
		LEFT JOIN annotation_locations l ON l.book_id = a.book_id WHERE a.purged = 0 ORDER BY a.book_id`)
	if err != nil {
		return 0, err
	}
	type book struct {
		id  int64
		key string
	}
	var books []book
	for rows.Next() {
		var b book
		if err := rows.Scan(&b.id, &b.key); err != nil {
			rows.Close()
			return 0, err
		}
		books = append(books, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, b := range books {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		_, sha, pages := s.bookSource(ctx, b.id)
		if b.key == locatedKey(sha, pages) {
			continue
		}
		if err := s.Relocate(ctx, b.id); errors.Is(err, errUnreadable) {
			continue // logged; tried again next time
		} else if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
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
