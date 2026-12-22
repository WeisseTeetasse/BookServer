package highlights

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Highlight is one annotation as UIs see it.
type Highlight struct {
	ID           int64      `json:"id"`
	BookID       int64      `json:"bookId"`
	BookTitle    string     `json:"bookTitle"`
	Authors      []string   `json:"authors"`
	CoverVersion int64      `json:"coverVersion"`
	CoverColor   string     `json:"coverColor,omitempty"`
	Kind         string     `json:"kind"` // highlight | note | bookmark
	Text         string     `json:"text"`
	Note         *string    `json:"note"`
	Color        *string    `json:"color"`
	ChapterTitle *string    `json:"chapterTitle"`
	Position     *float64   `json:"position"`
	PageLabel    *string    `json:"pageLabel"`
	PageSource   *string    `json:"pageSource"` // print | estimate
	Starred      bool       `json:"starred"`
	DeviceName   *string    `json:"deviceName"`
	Source       string     `json:"source"` // kobo | web
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
	DeletedAt    *time.Time `json:"deletedAt"`
	DeletedBy    *string    `json:"deletedBy"` // kobo | user
	OnHardcover  bool       `json:"onHardcover"`
	// HardcoverLinked: the book is linked, so this can be sent.
	HardcoverLinked bool       `json:"hardcoverLinked"`
	HardcoverSentAt *time.Time `json:"hardcoverSentAt"`
}

// Query selects highlights.
type Query struct {
	BookID  int64
	Search  string
	Kinds   []string // default: highlight, note
	Starred bool
	Trash   bool   // only deleted ones still in the trash
	Sort    string // newest (default) | oldest | book (book, then position)
	Limit   int
	Offset  int
}

const cols = `a.id, a.book_id, b.title, b.cover_version, COALESCE(b.cover_color, ''), a.kind, a.text, a.note, a.color,
	a.chapter_title, a.position, a.page_label, a.page_source, a.starred, d.name, a.source, a.created_at, a.updated_at,
	a.deleted_at, a.deleted_by, a.hc_journal_id IS NOT NULL, b.hardcover_id IS NOT NULL, a.hc_sent_at,
	COALESCE((SELECT json_group_array(name) FROM (SELECT au.name FROM book_authors ba JOIN authors au ON au.id = ba.author_id
		WHERE ba.book_id = a.book_id ORDER BY ba.position)), '[]')`

const from = ` FROM annotations a JOIN books b ON b.id = a.book_id LEFT JOIN kobo_devices d ON d.id = a.device_id`

func scan(sc interface{ Scan(...any) error }) (Highlight, error) {
	var h Highlight
	var authors string
	var deleted, sentAt sql.NullTime
	err := sc.Scan(&h.ID, &h.BookID, &h.BookTitle, &h.CoverVersion, &h.CoverColor, &h.Kind, &h.Text, &h.Note, &h.Color,
		&h.ChapterTitle, &h.Position, &h.PageLabel, &h.PageSource, &h.Starred, &h.DeviceName, &h.Source, &h.CreatedAt, &h.UpdatedAt,
		&deleted, &h.DeletedBy, &h.OnHardcover, &h.HardcoverLinked, &sentAt, &authors)
	if err != nil {
		return h, err
	}
	if deleted.Valid {
		h.DeletedAt = &deleted.Time
	}
	if sentAt.Valid {
		h.HardcoverSentAt = &sentAt.Time
	}
	_ = json.Unmarshal([]byte(authors), &h.Authors)
	if h.Authors == nil {
		h.Authors = []string{}
	}
	return h, nil
}

// List returns one page of highlights and how many match in all.
func (s *Service) List(ctx context.Context, q Query) ([]Highlight, int, error) {
	where := []string{}
	args := []any{}
	if q.Trash {
		where = append(where, "a.deleted_at IS NOT NULL AND a.purged = 0 AND a.deleted_at >= ?")
		args = append(args, time.Now().UTC().AddDate(0, 0, -TrashDays))
	} else {
		where = append(where, "a.deleted_at IS NULL")
	}
	if q.BookID > 0 {
		where = append(where, "a.book_id = ?")
		args = append(args, q.BookID)
	}
	kinds := q.Kinds
	if len(kinds) == 0 {
		kinds = []string{"highlight", "note"}
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(kinds)), ",")
	where = append(where, "a.kind IN ("+ph+")")
	for _, k := range kinds {
		args = append(args, k)
	}
	if q.Starred {
		where = append(where, "a.starred = 1")
	}
	if t := strings.TrimSpace(q.Search); t != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(t) + "%"
		where = append(where, `(a.text LIKE ? ESCAPE '\' OR a.note LIKE ? ESCAPE '\' OR b.title LIKE ? ESCAPE '\' OR a.chapter_title LIKE ? ESCAPE '\'
			OR EXISTS (SELECT 1 FROM book_authors ba JOIN authors au ON au.id = ba.author_id WHERE ba.book_id = a.book_id AND au.name LIKE ? ESCAPE '\'))`)
		args = append(args, like, like, like, like, like)
	}
	w := " WHERE " + strings.Join(where, " AND ")
	var total int
	if err := s.Store.R.QueryRowContext(ctx, "SELECT COUNT(*)"+from+w, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := " ORDER BY a.created_at DESC, a.id DESC"
	switch q.Sort {
	case "oldest":
		order = " ORDER BY a.created_at, a.id"
	case "book":
		order = " ORDER BY b.sort_title, a.book_id, COALESCE(a.position, a.chapter_progress, 0), a.id"
	}
	if q.Trash {
		order = " ORDER BY a.deleted_at DESC, a.id DESC"
	}
	limit := q.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.Store.R.QueryContext(ctx, "SELECT "+cols+from+w+order+" LIMIT ? OFFSET ?", append(args, limit, max(q.Offset, 0))...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Highlight{}
	for rows.Next() {
		h, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, h)
	}
	return out, total, rows.Err()
}

func (s *Service) Get(ctx context.Context, id int64) (Highlight, error) {
	h, err := scan(s.Store.R.QueryRowContext(ctx, "SELECT "+cols+from+" WHERE a.id = ? AND a.purged = 0", id))
	if errors.Is(err, sql.ErrNoRows) {
		return h, ErrNotFound
	}
	return h, err
}

// Summary counts highlights for page headers.
type Summary struct {
	Highlights int `json:"highlights"` // highlights and notes
	Books      int `json:"books"`
	Starred    int `json:"starred"`
	Trash      int `json:"trash"`
}

func (s *Service) Summary(ctx context.Context) (Summary, error) {
	var out Summary
	err := s.Store.R.QueryRowContext(ctx, `SELECT
		COUNT(*) FILTER (WHERE deleted_at IS NULL AND kind != 'bookmark'),
		COUNT(DISTINCT book_id) FILTER (WHERE deleted_at IS NULL AND kind != 'bookmark'),
		COUNT(*) FILTER (WHERE deleted_at IS NULL AND kind != 'bookmark' AND starred = 1),
		COUNT(*) FILTER (WHERE deleted_at IS NOT NULL AND purged = 0 AND deleted_at >= ?)
		FROM annotations`, time.Now().UTC().AddDate(0, 0, -TrashDays)).Scan(&out.Highlights, &out.Books, &out.Starred, &out.Trash)
	return out, err
}

// SetStarred stars or unstars a highlight.
func (s *Service) SetStarred(ctx context.Context, id int64, starred bool) (Highlight, error) {
	h, err := s.Get(ctx, id)
	if err != nil {
		return h, err
	}
	if _, err := s.Store.W.ExecContext(ctx, `UPDATE annotations SET starred = ?, updated_at = ? WHERE id = ?`, starred, time.Now().UTC(), id); err != nil {
		return h, err
	}
	s.changed(h.BookID)
	return s.Get(ctx, id)
}

// Delete moves a highlight to the trash. One made on a Kobo stays there; a web
// highlight that went to the Kobo is taken off it again (tokobo.go).
func (s *Service) Delete(ctx context.Context, id int64) error {
	h, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if h.DeletedAt != nil {
		return nil
	}
	now := time.Now().UTC()
	if _, err := s.Store.W.ExecContext(ctx, `UPDATE annotations SET deleted_at = ?, deleted_by = 'user', updated_at = ? WHERE id = ?`, now, now, id); err != nil {
		return err
	}
	if err := tryAgain(ctx, s.Store.W, id); err != nil {
		return err
	}
	s.changed(h.BookID)
	return nil
}

// Restore takes a highlight out of the trash. One deleted on a Kobo is marked
// as restored, so that the Kobo cloud's next set, which lacks it, does not
// delete it again (ReplaceFromKobo).
func (s *Service) Restore(ctx context.Context, id int64) (Highlight, error) {
	h, err := s.Get(ctx, id)
	if err != nil {
		return h, err
	}
	if _, err := s.Store.W.ExecContext(ctx, `UPDATE annotations SET deleted_at = NULL, deleted_by = NULL,
		restored = CASE WHEN deleted_by = 'kobo' THEN 1 ELSE restored END, updated_at = ? WHERE id = ?`,
		time.Now().UTC(), id); err != nil {
		return h, err
	}
	if err := tryAgain(ctx, s.Store.W, id); err != nil {
		return h, err
	}
	s.changed(h.BookID)
	return s.Get(ctx, id)
}

// cleanTrash ends the 30 days: highlights deleted on the Kobo go for good;
// ones deleted here are hidden for good but kept for the Kobo.
func (s *Service) cleanTrash(ctx context.Context) error {
	cut := time.Now().UTC().AddDate(0, 0, -TrashDays)
	if _, err := s.Store.W.ExecContext(ctx, `DELETE FROM annotations WHERE deleted_by = 'kobo' AND deleted_at < ? AND hc_journal_id IS NULL`, cut); err != nil {
		return err
	}
	// One still on Hardcover stays until its quote is taken off (BS-25):
	// the quote sender does not see purged highlights.
	_, err := s.Store.W.ExecContext(ctx, `UPDATE annotations SET purged = 1 WHERE deleted_by = 'user' AND deleted_at < ? AND purged = 0
		AND hc_journal_id IS NULL`, cut)
	return err
}
