package importer

import (
	"context"
	"database/sql"
	"time"
)

// Queue only explicit deletion of the last local link. An ordinary duplicate
// cleanup must not imply a remote deletion.
func prepareRemoval(ctx context.Context, tx *sql.Tx, id int64) (bool, error) {
	_, err := tx.ExecContext(ctx, `INSERT INTO removed_reading
 SELECT b.id,l.at,max(0,coalesce(l.progress,0)-coalesce(l.progress_was,0)) *
 coalesce(b.page_count,u.edition_pages,h.pages,0),coalesce(l.minutes,0)
 FROM reading_log l JOIN books b ON b.id=l.book_id
 LEFT JOIN hc_user_books u ON u.hc_book_id=b.hardcover_id
 LEFT JOIN hc_books h ON h.id=b.hardcover_id
 WHERE l.source='library' AND b.id=?`, id)
	if err != nil {
		return false, err
	}
	// Match the source of KoboMinutesAll, not the sum of device baselines.
	_, err = tx.ExecContext(ctx, `INSERT INTO removed_minutes SELECT book_id,max(coalesce(spent_minutes,0)+web_minutes-look_minutes,0) FROM kobo_reading WHERE book_id=? AND (spent_minutes IS NOT NULL OR web_minutes>0)`, id)
	if err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO hc_removals(hc_book_id,user_book_id,title,queued_at,next_at)
 SELECT b.hardcover_id,u.user_book_id,b.title,?2,?2 FROM books b
 LEFT JOIN hc_user_books u ON u.hc_book_id=b.hardcover_id
 WHERE b.id=?1 AND b.hardcover_id IS NOT NULL AND NOT EXISTS
 (SELECT 1 FROM books other WHERE other.hardcover_id=b.hardcover_id AND other.id<>b.id)`, id, time.Now().UTC())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
