package kobo

import (
	"context"
	"database/sql"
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
}

// RecentlySent lists the books most recently sent (new or changed) to any
// Kobo, newest first.
func (s *Service) RecentlySent(ctx context.Context, limit int) ([]SentBook, error) {
	rows, err := s.Store.R.QueryContext(ctx, `
		SELECT COALESCE(b.id, 0), COALESCE(b.title, ''), COALESCE(b.cover_version, 0), COALESCE(b.cover_color, ''),
		       COALESCE((SELECT group_concat(name, ', ') FROM (SELECT a.name FROM book_authors ba JOIN authors a ON a.id = ba.author_id
		                 WHERE ba.book_id = b.id ORDER BY ba.position)), ''),
		       d.id, d.name, db.synced_at, db.archived
		FROM kobo_device_books db
		JOIN kobo_devices d ON d.id = db.device_id
		LEFT JOIN books b ON b.uuid = db.book_uuid
		ORDER BY db.synced_at DESC, b.title
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SentBook{}
	for rows.Next() {
		var b SentBook
		var archived sql.NullBool
		if err := rows.Scan(&b.BookID, &b.Title, &b.CoverVersion, &b.CoverColor, &b.Authors,
			&b.DeviceID, &b.DeviceName, &b.SyncedAt, &archived); err != nil {
			return nil, err
		}
		b.RemovedOnKobo = archived.Bool
		if b.BookID == 0 {
			b.Title = "A book no longer in the library"
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
