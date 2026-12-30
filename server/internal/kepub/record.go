package kepub

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
)

// recordContents works out, for every KEPUB made before this was recorded,
// whether its contents list was filled in: then it is not the EPUB's. It reads
// two files per book, once; a book whose files can't be read is looked at
// again after the next start.
func (s *Service) recordContents(ctx context.Context) {
	type row struct {
		id                                  int64
		converter, source, kepub, sourceSHA string
	}
	rows, err := s.Store.R.QueryContext(ctx, `SELECT k.book_id, k.converter, e.path, kf.path, e.sha256
		FROM kepub_status k
		JOIN book_files e ON e.book_id = k.book_id AND e.format = 'epub' AND e.sha256 = k.source_sha256
		JOIN book_files kf ON kf.book_id = k.book_id AND kf.format = 'kepub'
		WHERE k.contents_filled IS NULL AND k.error IS NULL`)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("Could not look for contents lists filled in earlier", "code", "KEP-212", "err", err)
		}
		return
	}
	var todo []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.converter, &r.source, &r.kepub, &r.sourceSHA); err != nil {
			break
		}
		// Only these can have had their list filled in by this package.
		if strings.HasPrefix(r.converter, sameFamily) {
			todo = append(todo, r)
		}
	}
	rows.Close()

	for _, r := range todo {
		if ctx.Err() != nil {
			return
		}
		same, err := sameContents(filepath.Join(s.Paths.Root, r.kepub), filepath.Join(s.Paths.Root, r.source))
		if err != nil {
			continue
		}
		// Not over what a conversion has recorded meanwhile.
		if _, err := s.Store.W.ExecContext(ctx, `UPDATE kepub_status SET contents_filled = ?
			WHERE book_id = ? AND source_sha256 = ? AND contents_filled IS NULL`, !same, r.id, r.sourceSHA); err != nil && ctx.Err() == nil {
			slog.Warn("Could not record a filled in contents list", "code", "KEP-212", "book", r.id, "err", err)
			return
		}
	}
}
