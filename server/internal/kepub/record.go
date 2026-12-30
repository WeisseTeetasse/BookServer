package kepub

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"bookserver/internal/epub"
)

// recordContents works out, for every KEPUB made before this was recorded,
// whether its contents list was filled in: then it is not the EPUB's. It reads
// two files per book, once. A book whose files can't be read stays unknown and
// is looked at again after the next start.
func (s *Service) recordContents(ctx context.Context) {
	type row struct {
		id                                           int64
		converter, source, kepub, sourceSHA, fileSHA string
	}
	failed := func(err error) {
		if ctx.Err() == nil {
			slog.Warn("Could not look for contents lists filled in earlier", "code", "KEP-212", "err", err)
		}
	}
	rows, err := s.Store.R.QueryContext(ctx, `SELECT k.book_id, k.converter, e.path, kf.path, e.sha256, kf.sha256
		FROM kepub_status k
		JOIN book_files e ON e.book_id = k.book_id AND e.format = 'epub' AND e.sha256 = k.source_sha256
		JOIN book_files kf ON kf.book_id = k.book_id AND kf.format = 'kepub'
		WHERE k.contents_filled IS NULL AND k.error IS NULL`)
	if err != nil {
		failed(err)
		return
	}
	defer rows.Close()
	var todo []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.converter, &r.source, &r.kepub, &r.sourceSHA, &r.fileSHA); err != nil {
			failed(err)
			return
		}
		// Only these can have had their list filled in by this package.
		if strings.HasPrefix(r.converter, sameFamily) {
			todo = append(todo, r)
		}
	}
	if err := rows.Err(); err != nil {
		failed(err)
		return
	}
	rows.Close()

	for _, r := range todo {
		if ctx.Err() != nil {
			return
		}
		want, ok := listedIn(filepath.Join(s.Paths.Root, r.source))
		if !ok {
			continue
		}
		got, ok := listedIn(filepath.Join(s.Paths.Root, r.kepub))
		if !ok {
			continue
		}
		// Not over what a conversion has recorded meanwhile, one that failed
		// and removed the KEPUB looked at here included.
		if _, err := s.Store.W.ExecContext(ctx, `UPDATE kepub_status SET contents_filled = ?
			WHERE book_id = ? AND source_sha256 = ? AND contents_filled IS NULL AND error IS NULL
			AND EXISTS (SELECT 1 FROM book_files f WHERE f.book_id = kepub_status.book_id AND f.format = 'kepub' AND f.sha256 = ?)`,
			!slices.Equal(got, want), r.id, r.sourceSHA, r.fileSHA); err != nil {
			failed(err)
			return
		}
	}
}

// listedIn is a book file's contents list; ok is false when the file can't be
// read as a book, which says nothing about its list.
func listedIn(name string) (list []epub.ContentsEntry, ok bool) {
	b, err := epub.Open(name)
	if err != nil {
		return nil, false
	}
	defer b.Close()
	list = b.ListedContents()
	return list, b.ReadErr() == nil
}
