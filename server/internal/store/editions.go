package store

import (
	"context"
	"database/sql"
)

// Review has one slot per newer book. Do not overwrite a question the user
// could be answering. Further pairs wait until the current pair is resolved.
func OfferEditions(ctx context.Context, tx *sql.Tx) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `INSERT INTO review_items(kind,book_id,other_book_id,reason,created_at)
 SELECT 'duplicate',p.newer,p.older,p.reason,current_timestamp FROM edition_pairs p
 WHERE p.decided_at IS NULL AND NOT EXISTS(SELECT 1 FROM review_items WHERE kind='duplicate' AND book_id=p.newer)
 AND p.older=(SELECT min(x.older) FROM edition_pairs x WHERE x.newer=p.newer AND x.decided_at IS NULL)
 RETURNING id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// LinkedEditions runs in the same transaction for automatic and manual matches.
func LinkedEditions(ctx context.Context, tx *sql.Tx, id int64) ([]int64, error) {
	_, err := tx.ExecContext(ctx, `INSERT INTO edition_pairs(newer,older,reason)
 SELECT max(a.book_id,b.book_id),min(a.book_id,b.book_id),'sameHardcoverBook'
 FROM edition_links a JOIN edition_links b ON a.hc_id=b.hc_id AND a.book_id<>b.book_id
 WHERE a.book_id=? AND NOT EXISTS(SELECT 1 FROM edition_skip WHERE book_id=max(a.book_id,b.book_id))
 ON CONFLICT DO NOTHING`, id)
	if err != nil {
		return nil, err
	}
	return OfferEditions(ctx, tx)
}
