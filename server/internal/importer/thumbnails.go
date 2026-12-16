package importer

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"bookserver/internal/covers"
	"bookserver/internal/jobs"
	"bookserver/internal/store/dbq"
)

// ThumbnailsKind rebuilds every thumbnail (and cover colour) from the stored
// originals, e.g. after covers.ThumbWidth changed. Safe to repeat.
func (im *Importer) ThumbnailsKind() jobs.Kind {
	return jobs.Kind{Title: "Rebuild thumbnails", Run: im.rebuildThumbnails}
}

func (im *Importer) rebuildThumbnails(ctx context.Context, r *jobs.Run) (any, error) {
	books, err := im.Store.RQ.ListBooksWithCover(ctx)
	if err != nil {
		return nil, err
	}
	done, failed := 0, 0
	var changed []int64
	for i, b := range books {
		if err := ctx.Err(); err != nil {
			return map[string]any{"rebuilt": done, "failed": failed}, err
		}
		r.Progress(float64(i)/float64(len(books)), fmt.Sprintf("%d of %d", i+1, len(books)))
		color, err := covers.RebuildThumb(im.Paths, b.Uuid)
		if err != nil {
			slog.WarnContext(ctx, "Could not rebuild a cover thumbnail", "code", "THM-210", "book", b.ID, "err", err)
			failed++
			continue
		}
		if err := im.Store.WQ.CoverRebuilt(ctx, dbq.CoverRebuiltParams{CoverColor: sql.NullString{String: color, Valid: true}, ID: b.ID}); err != nil {
			return nil, err
		}
		done++
		changed = append(changed, b.ID)
		if len(changed) >= 200 {
			im.notify("updated", changed)
			changed = nil
		}
	}
	im.notify("updated", changed)
	return map[string]any{"rebuilt": done, "failed": failed}, nil
}

func (im *Importer) notify(action string, ids []int64) {
	if len(ids) > 0 && im.Library != nil {
		im.Library(action, ids)
	}
}
