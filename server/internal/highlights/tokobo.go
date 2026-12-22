package highlights

// Web highlights on their way to the Kobo. They go to Kobo's cloud, one by
// one, and the Kobo fetches them from there with its next list of the book
// (internal/kobo/web_highlights.go sends them).
//
// annotation_cloud says what the cloud has. A web highlight that differs from
// it is still to be sent: a new one, a changed note, or one deleted here.
// Only what is compared decides, never a time: the cloud puts its own time on
// everything it takes.
//
// A Kobo's own highlights are never sent, changed or deleted from here.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// maxRefusals is how often a change is offered to a cloud that turns it down.
// A new change of the highlight, or of the setting, starts over.
const maxRefusals = 5

// KoboChange is one web highlight to add or change in Kobo's cloud, or to
// remove from it.
type KoboChange struct {
	id     int64
	KoboID string
	Remove bool
	Note   *string
	Raw    json.RawMessage // as a Kobo would send it; nil for Remove
}

const (
	cloudJoin = ` FROM annotations a LEFT JOIN annotation_cloud w ON w.annotation_id = a.id`
	// notInCloud: the cloud does not have the highlight as it is here. One
	// deleted on the Kobo is gone there already.
	notInCloud = `a.source = 'web' AND a.kind != 'bookmark' AND (
		(a.deleted_at IS NULL AND (w.annotation_id IS NULL OR w.in_cloud = 0 OR w.note IS NOT a.note))
		OR (a.deleted_by IS 'user' AND w.in_cloud IS 1))`
)

// WaitingForKobo lists the books with web highlights to send.
func (s *Service) WaitingForKobo(ctx context.Context) ([]int64, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT DISTINCT a.book_id`+cloudJoin+` WHERE `+notInCloud+`
		AND COALESCE(w.refused, 0) < ? ORDER BY a.book_id`, maxRefusals)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ToKobo is what has to go to Kobo's cloud for the book, oldest first. A
// highlight whose words are not in the book's KEPUB stays here: on the Kobo
// it would mark other words.
func (s *Service) ToKobo(ctx context.Context, bookID int64) ([]KoboChange, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT a.id, a.kobo_id, a.deleted_at IS NOT NULL, a.note, a.text, a.kobo_json`+cloudJoin+`
		WHERE a.book_id = ? AND `+notInCloud+` AND COALESCE(w.refused, 0) < ? ORDER BY a.id`, bookID, maxRefusals)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KoboChange
	var stored []storedHighlight
	for rows.Next() {
		var c KoboChange
		var h storedHighlight
		if err := rows.Scan(&c.id, &c.KoboID, &c.Remove, &c.Note, &h.Text, &h.json); err != nil {
			return nil, err
		}
		out, stored = append(out, c), append(stored, h)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return nil, err
	}
	p := s.placer(ctx, bookID)
	defer p.close()
	send := out[:0]
	for i, c := range out {
		if !c.Remove {
			if c.Raw, err = forKobo(stored[i], p); err != nil {
				return nil, fmt.Errorf("highlight %d: %w", c.id, err)
			}
			if c.Raw == nil {
				if err := s.problem(ctx, c.id, "its words are not in the book's file any more", false); err != nil {
					return nil, err
				}
				continue
			}
		}
		send = append(send, c)
	}
	return send, nil
}

// forKobo is the highlight as a Kobo would send it, at its place in the file
// the book has now; nil when its words are not there.
func forKobo(h storedHighlight, p *placer) (json.RawMessage, error) {
	r := h.shown(p).Range
	if r == nil {
		return nil, nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(h.json), &obj); err != nil {
		return nil, err
	}
	loc, _ := obj["location"].(map[string]any)
	span, _ := loc["span"].(map[string]any)
	if span == nil {
		return nil, errors.New("no place in its Kobo form")
	}
	span["chapterFilename"] = r.File
	span["startPath"], span["startChar"] = koboPath(r.Start.Span), r.Start.Char
	span["endPath"], span["endChar"] = koboPath(r.End.Span), r.End.Char
	return json.Marshal(obj)
}

// InCloud: Kobo's cloud took the change.
func (s *Service) InCloud(ctx context.Context, c KoboChange) error {
	now := s.now().UTC()
	if c.Remove {
		_, err := s.Store.W.ExecContext(ctx, `UPDATE annotation_cloud SET in_cloud = 0, note = NULL, on_kobo_at = NULL, sent_at = ?,
			refused = 0, problem = NULL WHERE annotation_id = ?`, now, c.id)
		return err
	}
	if err := cloudShows(ctx, s.Store.W, c.id, c.Note); err != nil {
		return err
	}
	_, err := s.Store.W.ExecContext(ctx, `UPDATE annotation_cloud SET sent_at = ? WHERE annotation_id = ?`, now, c.id)
	return err
}

// Refused: Kobo's cloud turned the change down.
func (s *Service) Refused(ctx context.Context, c KoboChange, why string) error {
	return s.problem(ctx, c.id, why, true)
}

func (s *Service) problem(ctx context.Context, id int64, why string, refused bool) error {
	_, err := s.Store.W.ExecContext(ctx, `INSERT INTO annotation_cloud (annotation_id, refused, problem) VALUES (?1, ?2, ?3)
		ON CONFLICT (annotation_id) DO UPDATE SET refused = refused + ?2, problem = ?3`, id, refused, why)
	return err
}

// tryAgain forgets earlier refusals of a highlight that was changed here.
func tryAgain(ctx context.Context, db execer, id int64) error {
	_, err := db.ExecContext(ctx, `UPDATE annotation_cloud SET refused = 0, problem = NULL WHERE annotation_id = ?`, id)
	return err
}

// RetryToKobo forgets all refusals (the setting was changed).
func (s *Service) RetryToKobo(ctx context.Context) error {
	_, err := s.Store.W.ExecContext(ctx, `UPDATE annotation_cloud SET refused = 0, problem = NULL WHERE refused > 0 OR problem IS NOT NULL`)
	return err
}

// OnKobo: a Kobo fetched the book's list with these highlights.
func (s *Service) OnKobo(ctx context.Context, bookID int64, koboIDs []string) error {
	ids, err := json.Marshal(koboIDs)
	if err != nil {
		return err
	}
	_, err = s.Store.W.ExecContext(ctx, `UPDATE annotation_cloud SET on_kobo_at = ? WHERE in_cloud = 1 AND on_kobo_at IS NULL
		AND annotation_id IN (SELECT id FROM annotations WHERE book_id = ? AND source = 'web' AND kobo_id IN (SELECT value FROM json_each(?)))`,
		s.now().UTC(), bookID, string(ids))
	return err
}

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// cloudShows notes that the cloud has the web highlight, with this note.
func cloudShows(ctx context.Context, db execer, id int64, note *string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO annotation_cloud (annotation_id, in_cloud, note) VALUES (?1, 1, ?2)
		ON CONFLICT (annotation_id) DO UPDATE SET in_cloud = 1, note = ?2, refused = 0, problem = NULL,
			on_kobo_at = CASE WHEN in_cloud = 1 AND note IS ?2 THEN on_kobo_at END`, id, note)
	return err
}

// webCopy handles a copy of a web highlight that came from a Kobo or its
// cloud: it notes what is there. skip: the note here was changed and still
// has to go there, so a list has no say about it. The cloud's time is no help
// with that: it is when the cloud got the copy, not when the note was written.
func webCopy(ctx context.Context, tx *sql.Tx, id int64, there *string, list bool) (skip bool, err error) {
	var here, before *string
	var known bool
	if err := tx.QueryRowContext(ctx, `SELECT a.note, COALESCE(w.in_cloud, 0), w.note`+cloudJoin+` WHERE a.id = ?`, id).
		Scan(&here, &known, &before); err != nil {
		return false, err
	}
	if err := cloudShows(ctx, tx, id, there); err != nil {
		return false, err
	}
	return list && known && !sameText(before, here) && !sameText(there, here), nil
}

// goneFromCloud: a Kobo deleted the highlight, which takes it out of the
// cloud. Restored here, a web highlight goes there again.
func goneFromCloud(ctx context.Context, tx *sql.Tx, koboID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE annotation_cloud SET in_cloud = 0, note = NULL, on_kobo_at = NULL
		WHERE annotation_id = (SELECT id FROM annotations WHERE kobo_id = ?)`, koboID)
	return err
}

// KoboSummary says how far the web highlights are.
type KoboSummary struct {
	Waiting int // changes for the next sync
	Sent    int // in the cloud, not yet fetched by a Kobo
	OnKobo  int
	Failed  int    // changes that could not be sent
	Problem string // why, of the latest of those
	// Books has every book with highlights made in the web reader.
	Books []WebBook
}

// WebBook is a book with highlights made in the web reader.
type WebBook struct {
	ID         int64
	Title      string
	Highlights int
}

// KoboSummary counts the web highlights of one book, or of all (0).
func (s *Service) KoboSummary(ctx context.Context, bookID int64) (KoboSummary, error) {
	out := KoboSummary{Books: []WebBook{}}
	var problem sql.NullString
	err := s.Store.R.QueryRowContext(ctx, `SELECT
		COUNT(*) FILTER (WHERE waiting AND problem IS NULL),
		COUNT(*) FILTER (WHERE NOT waiting AND live AND on_kobo_at IS NULL),
		COUNT(*) FILTER (WHERE NOT waiting AND live AND on_kobo_at IS NOT NULL),
		COUNT(*) FILTER (WHERE waiting AND problem IS NOT NULL),
		(SELECT w.problem`+cloudJoin+` WHERE `+notInCloud+` AND w.problem IS NOT NULL AND (?1 = 0 OR a.book_id = ?1) ORDER BY a.updated_at DESC LIMIT 1)
		FROM (SELECT `+notInCloud+` AS waiting, a.deleted_at IS NULL AS live, w.on_kobo_at, w.problem`+cloudJoin+`
			WHERE a.source = 'web' AND a.kind != 'bookmark' AND (?1 = 0 OR a.book_id = ?1))`, bookID).
		Scan(&out.Waiting, &out.Sent, &out.OnKobo, &out.Failed, &problem)
	if err != nil {
		return out, err
	}
	out.Problem = problem.String
	rows, err := s.Store.R.QueryContext(ctx, `SELECT b.id, b.title, COUNT(*) FROM annotations a JOIN books b ON b.id = a.book_id
		WHERE a.source = 'web' AND a.kind != 'bookmark' AND a.deleted_at IS NULL GROUP BY b.id ORDER BY b.sort_title, b.id`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var b WebBook
		if err := rows.Scan(&b.ID, &b.Title, &b.Highlights); err != nil {
			return out, err
		}
		out.Books = append(out.Books, b)
	}
	return out, rows.Err()
}

// noteOf is the note of a Kobo's copy; nil without one.
func (a KoboAnnotation) noteOf() *string {
	return cleanNote(a.NoteText)
}

// SameNote: the cloud's copy of the highlight has the note that was sent.
func (c KoboChange) SameNote(raw json.RawMessage) bool {
	var a KoboAnnotation
	return json.Unmarshal(raw, &a) == nil && strings.EqualFold(a.ID, c.KoboID) && sameText(a.noteOf(), c.Note)
}
