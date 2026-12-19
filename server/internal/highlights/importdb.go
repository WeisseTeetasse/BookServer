package highlights

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// ImportResult sums up a KoboReader.sqlite import.
type ImportResult struct {
	Imported       int `json:"imported"`
	Books          int `json:"books"`
	Skipped        int `json:"skipped"`
	UnmatchedBooks int `json:"unmatchedBooks"`
}

var ErrNotKoboDB = errors.New("not a Kobo database (KoboReader.sqlite)")

// ImportKoboDB reads the highlights, notes and bookmarks of a Kobo's
// database file (.kobo/KoboReader.sqlite). Books are matched by the id our
// sync gave them, else by title. A one-time import; known highlights keep
// their newer copy.
func (s *Service) ImportKoboDB(ctx context.Context, file string) (ImportResult, error) {
	var res ImportResult
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(file)+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		return res, err
	}
	defer db.Close()
	cols := map[string]bool{}
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info('Bookmark')`)
	if err != nil {
		return res, ErrNotKoboDB
	}
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		cols[strings.ToLower(n)] = true
	}
	rows.Close()
	if !cols["bookmarkid"] || !cols["volumeid"] || !cols["text"] {
		return res, ErrNotKoboDB
	}
	opt := func(name, def string) string {
		if cols[strings.ToLower(name)] {
			return "b." + name
		}
		return def
	}
	q := fmt.Sprintf(`SELECT b.BookmarkID, b.VolumeID, COALESCE(%s, ''), COALESCE(%s, ''), COALESCE(%s, 0), COALESCE(%s, ''), COALESCE(%s, 0),
		COALESCE(b.Text, ''), COALESCE(%s, ''), COALESCE(%s, ''), COALESCE(%s, ''), %s, COALESCE(%s, ''), COALESCE(%s, ''), %s,
		COALESCE((SELECT c.Title FROM content c WHERE c.ContentID = b.ContentID), ''),
		COALESCE((SELECT c.Title FROM content c WHERE c.ContentID = b.VolumeID), '')
		FROM Bookmark b`,
		opt("ContentID", "''"), opt("StartContainerPath", "''"), opt("StartOffset", "0"), opt("EndContainerPath", "''"), opt("EndOffset", "0"),
		opt("Annotation", "''"), opt("DateCreated", "''"), opt("DateModified", "''"), opt("ChapterProgress", "NULL"),
		opt("Type", "''"), opt("Hidden", "''"), opt("Color", "NULL"))
	rows, err = db.QueryContext(ctx, q)
	if err != nil {
		return res, fmt.Errorf("%w: %v", ErrNotKoboDB, err)
	}
	type item struct {
		raw     json.RawMessage
		id      string
		created time.Time
	}
	byVolume := map[string][]item{}
	titles := map[string]string{}
	for rows.Next() {
		var (
			id, volume, contentID, startPath, endPath, text, note, created, modified, typ, hidden, chapter, volTitle string
			startOff, endOff                                                                                         int
			progress                                                                                                 sql.NullFloat64
			color                                                                                                    sql.NullInt64
		)
		if err := rows.Scan(&id, &volume, &contentID, &startPath, &startOff, &endPath, &endOff, &text, &note, &created, &modified,
			&progress, &typ, &hidden, &color, &chapter, &volTitle); err != nil {
			rows.Close()
			return res, err
		}
		if strings.EqualFold(hidden, "true") || hidden == "1" {
			res.Skipped++
			continue
		}
		kind := strings.ToLower(typ)
		switch {
		case kind == "dogear":
		case strings.TrimSpace(note) != "":
			kind = "note"
		case strings.TrimSpace(text) != "":
			kind = "highlight"
		default:
			kind = "dogear"
		}
		mod := parseKoboTime(modified)
		if mod.IsZero() {
			mod = parseKoboTime(created)
		}
		span := map[string]any{
			"chapterFilename": chapterFile(volume, contentID),
			"chapterTitle":    chapter,
			"startPath":       startPath, "startChar": startOff,
			"endPath": endPath, "endChar": endOff,
		}
		if progress.Valid {
			span["chapterProgress"] = progress.Float64
		}
		obj := map[string]any{
			"id": id, "type": kind, "highlightedText": text, "location": map[string]any{"span": span},
			"attachments": map[string]any{}, "context": nil,
		}
		if !mod.IsZero() {
			obj["clientLastModifiedUtc"] = mod.Format("2006-01-02T15:04:05Z")
		}
		if strings.TrimSpace(note) != "" {
			obj["noteText"] = note
		}
		if color.Valid {
			obj["highlightColor"] = color.Int64
		}
		raw, _ := json.Marshal(obj)
		byVolume[volume] = append(byVolume[volume], item{raw: raw, id: id, created: parseKoboTime(created)})
		titles[volume] = volTitle
	}
	rows.Close()
	for volume, items := range byVolume {
		bookID := s.matchVolume(ctx, volume, titles[volume])
		if bookID == 0 {
			res.UnmatchedBooks++
			res.Skipped += len(items)
			continue
		}
		raws := make([]json.RawMessage, len(items))
		created := map[string]time.Time{}
		for i, it := range items {
			raws[i] = it.raw
			created[it.id] = it.created
		}
		n, err := s.ImportFromKobo(ctx, bookID, raws, created)
		if err != nil {
			return res, err
		}
		res.Imported += n
		res.Skipped += len(items) - n
		if n > 0 {
			res.Books++
		}
	}
	slog.Info(fmt.Sprintf("Imported %d highlight(s) from a Kobo database (%d book(s); %d skipped; %d book(s) not in the library).",
		res.Imported, res.Books, res.Skipped, res.UnmatchedBooks), "code", "HIL-120")
	return res, nil
}

// matchVolume finds the library book of a Kobo volume: by the id our sync
// gave it, else by its title when exactly one book has it.
func (s *Service) matchVolume(ctx context.Context, volume, title string) int64 {
	var id int64
	if err := s.Store.R.QueryRowContext(ctx, `SELECT id FROM books WHERE uuid = ?`, volume).Scan(&id); err == nil {
		return id
	}
	if title == "" {
		return 0
	}
	rows, err := s.Store.R.QueryContext(ctx, `SELECT id FROM books WHERE title = ? COLLATE NOCASE LIMIT 2`, title)
	if err != nil {
		return 0
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	if len(ids) == 1 {
		return ids[0]
	}
	return 0
}

// chapterFile gets the chapter path out of a Kobo ContentID
// ("<volume>!OEBPS!ch1.xhtml", "file:///...kepub.epub#(3)OEBPS/ch1.xhtml").
func chapterFile(volume, contentID string) string {
	c := strings.TrimPrefix(contentID, volume)
	if i := strings.Index(c, "#("); i >= 0 {
		if j := strings.Index(c[i:], ")"); j >= 0 {
			c = c[i+j+1:]
		}
	}
	c = strings.Trim(c, "!/")
	c = strings.ReplaceAll(c, "!", "/")
	if i := strings.Index(c, "#"); i >= 0 {
		c = c[:i]
	}
	return c
}

func parseKoboTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000", "2006-01-02T15:04:05", "2006-01-02 15:04:05.000", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, strings.TrimSuffix(s, "Z")); err == nil {
			return t.UTC()
		}
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
