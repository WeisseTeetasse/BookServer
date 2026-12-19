package kobo

import (
	"context"
	"time"
)

// SentBook is a book recently sent to a Kobo.
type SentBook struct {
	BookID        int64 // 0 when the book is no longer in the library
	Title         string
	Authors       string
	CoverVersion  int64
	CoverColor    string
	DeviceID      int64
	DeviceName    string
	SyncedAt      time.Time
	RemovedOnKobo bool
	Waiting       bool // sent; the Kobo confirms it at its next sync
}

// RecentlySent lists the books most recently sent (new or changed) to any
// Kobo, newest first: what the Kobos have and what is on the way to them.
func (s *Service) RecentlySent(ctx context.Context, limit int) ([]SentBook, error) {
	rows, err := s.Store.R.QueryContext(ctx, `
		SELECT COALESCE(b.id, 0), COALESCE(b.title, ''), COALESCE(b.cover_version, 0), COALESCE(b.cover_color, ''),
		       COALESCE((SELECT group_concat(name, ', ') FROM (SELECT a.name FROM book_authors ba JOIN authors a ON a.id = ba.author_id
		                 WHERE ba.book_id = b.id ORDER BY ba.position)), ''),
		       d.id, d.name, x.at, x.archived, x.waiting
		FROM (
			SELECT device_id, book_uuid, synced_at AS at, archived, 0 AS waiting FROM kobo_device_books db
			WHERE NOT EXISTS (SELECT 1 FROM kobo_sync_pending p WHERE p.device_id = db.device_id
				AND p.kind = 'book' AND p.item = db.book_uuid AND p.op IN ('put', 'delete'))
			UNION ALL
			SELECT p.device_id, p.item, p.sent_at, COALESCE(db.archived, 0), COALESCE(db.archived, 0) = 0
			FROM kobo_sync_pending p
			LEFT JOIN kobo_device_books db ON db.device_id = p.device_id AND db.book_uuid = p.item
			WHERE p.kind = 'book' AND p.op = 'put'
		) x
		JOIN kobo_devices d ON d.id = x.device_id
		LEFT JOIN books b ON b.uuid = x.book_uuid
		ORDER BY x.at DESC, b.title
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SentBook{}
	for rows.Next() {
		var b SentBook
		if err := rows.Scan(&b.BookID, &b.Title, &b.CoverVersion, &b.CoverColor, &b.Authors,
			&b.DeviceID, &b.DeviceName, &b.SyncedAt, &b.RemovedOnKobo, &b.Waiting); err != nil {
			return nil, err
		}
		if b.BookID == 0 {
			b.Title = "A book no longer in the library"
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
