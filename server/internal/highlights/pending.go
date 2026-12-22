package highlights

import (
	"context"
	"database/sql"
	"encoding/json"
)

// What a Kobo sends is stored here first and then goes on to Kobo's cloud.
// When the cloud refuses it or does not answer, its list of the book lacks
// the change until the Kobo sends it again. That list would then trash a new
// highlight, bring back a deleted one, or undo an edit. So each change is on
// record until the cloud has it, and until then a list has no say about that
// one highlight. The rest of the book follows the list as always.

// Expect puts the changes of an upload on record, before they are stored.
// upload names it, for Arrived. A newer upload of the same highlight takes
// the place of an older one.
func (s *Service) Expect(ctx context.Context, bookID int64, upload string, updated []json.RawMessage, deleted []string) error {
	tx, err := s.Store.W.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	put := func(koboID string, removed bool) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO annotation_pending (kobo_id, book_id, upload, removed) VALUES (?, ?, ?, ?)
			ON CONFLICT (kobo_id) DO UPDATE SET book_id = excluded.book_id, upload = excluded.upload, removed = excluded.removed`,
			koboID, bookID, upload, removed)
		return err
	}
	for _, raw := range updated {
		var a KoboAnnotation
		if json.Unmarshal(raw, &a) != nil || a.ID == "" {
			continue // upsert skips it too, and says so
		}
		if err := put(a.ID, false); err != nil {
			return err
		}
	}
	for _, id := range deleted {
		if err := put(id, true); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Arrived: Kobo's cloud took the upload.
func (s *Service) Arrived(ctx context.Context, upload string) error {
	_, err := s.Store.W.ExecContext(ctx, `DELETE FROM annotation_pending WHERE upload = ?`, upload)
	return err
}

// pendingOf returns a book's changes the cloud has not confirmed, by Kobo
// id; true: deleted on the Kobo.
func pendingOf(ctx context.Context, tx *sql.Tx, bookID int64) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT kobo_id, removed FROM annotation_pending WHERE book_id = ?`, bookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		var removed bool
		if err := rows.Scan(&id, &removed); err != nil {
			return nil, err
		}
		out[id] = removed
	}
	return out, rows.Err()
}

// confirmed: the cloud's list shows the change after all (its answer to the
// upload got lost).
func confirmed(ctx context.Context, tx *sql.Tx, koboID string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM annotation_pending WHERE kobo_id = ?`, koboID)
	return err
}
