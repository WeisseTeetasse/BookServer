package importer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"bookserver/internal/covers"
	"bookserver/internal/review"
	"bookserver/internal/store/dbq"
)

// Decisions for a suspected duplicate (review kind "duplicate"). The item's
// book is the new one, its other book the one that was already there.
const (
	ActionKeepBoth   = "keepBoth"   // two separate books
	ActionKeepOld    = "keepOld"    // delete the new book
	ActionReplaceOld = "replaceOld" // the old book gets the new file; the new book goes
)

// DuplicateKind is the review kind to register for suspected duplicates.
func (im *Importer) DuplicateKind() review.Kind {
	return review.Kind{
		Actions: []string{ActionKeepOld, ActionReplaceOld, ActionKeepBoth},
		Resolve: im.resolveDuplicate,
	}
}

func (im *Importer) resolveDuplicate(ctx context.Context, item dbq.ReviewItem, d review.Decision) (int64, error) {
	switch d.Action {
	case ActionKeepBoth:
		return 0, nil
	case ActionKeepOld:
		if err := im.DeleteBook(ctx, item.BookID); err != nil {
			return 0, err
		}
		return item.OtherBookID.Int64, nil
	case ActionReplaceOld:
		if !item.OtherBookID.Valid {
			return 0, errors.New("the other book is gone")
		}
		if err := im.moveFile(ctx, item.BookID, item.OtherBookID.Int64); err != nil {
			return 0, err
		}
		return item.OtherBookID.Int64, nil
	}
	return 0, fmt.Errorf("%w: %q", review.ErrBadAction, d.Action)
}

// DeleteBook removes a book: its database rows (reading state, shelves and
// review items go with it), authors, series and tags no other book uses,
// and its files and covers.
func (im *Importer) DeleteBook(ctx context.Context, id int64) error {
	return im.deleteBook(ctx, id, nil)
}

func (im *Importer) RemoveBook(ctx context.Context, id int64) (bool, error) {
	var queued bool
	err := im.deleteBook(ctx, id, &queued)
	return queued && err == nil, err
}

func (im *Importer) deleteBook(ctx context.Context, id int64, queued *bool) error {
	im.commit.Lock()
	defer im.commit.Unlock()
	var bookUUID string
	var files []dbq.BookFilePathsRow
	err := im.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		var err error
		if files, err = q.BookFilePaths(ctx, id); err != nil {
			return err
		}
		if queued != nil {
			*queued, err = prepareRemoval(ctx, tx, id)
			if err != nil {
				return err
			}
		}
		if bookUUID, err = q.DeleteBookRow(ctx, id); err != nil {
			return err
		}
		return prune(ctx, q)
	})
	if err != nil {
		return err
	}
	for _, f := range files {
		os.Remove(filepath.Join(im.Paths.Root, f.Path))
	}
	os.RemoveAll(filepath.Join(im.Paths.Books, bookUUID))
	covers.Remove(im.Paths, bookUUID)
	im.notify("removed", []int64{id})
	return nil
}

// moveFile gives oldID the EPUB of newID and deletes newID. The old book
// keeps its metadata, cover, reading state and links; a KEPUB made from its
// previous file is dropped (it is stale).
func (im *Importer) moveFile(ctx context.Context, newID, oldID int64) error {
	im.commit.Lock()
	defer im.commit.Unlock()

	newFile, err := im.Store.RQ.EpubFileOf(ctx, newID)
	if err != nil {
		return fmt.Errorf("the new book has no EPUB: %w", err)
	}
	oldInfo, err := im.Store.RQ.GetBookCoverInfo(ctx, oldID)
	if err != nil {
		return fmt.Errorf("the existing book is gone: %w", err)
	}
	oldBook, err := im.Store.RQ.GetBook(ctx, oldID)
	if err != nil {
		return err
	}
	oldFile, oldErr := im.Store.RQ.EpubFileOf(ctx, oldID)
	if oldErr != nil && !errors.Is(oldErr, sql.ErrNoRows) {
		return oldErr
	}

	// Put the new file next to the old book under a name of its own, so
	// the old file stays until the database points at the new one.
	rel := filepath.Join("books", oldInfo.Uuid, fileName(oldBook.Title)+".epub")
	if oldErr == nil && oldFile.Path == rel {
		rel = filepath.Join("books", oldInfo.Uuid, fileName(oldBook.Title)+" ("+time.Now().UTC().Format("20060102-150405")+").epub")
	}
	if err := placeFile(filepath.Join(im.Paths.Root, newFile.Path), filepath.Join(im.Paths.Root, rel)); err != nil {
		return err
	}

	var newUUID string
	var stale []string
	err = im.Store.InTx(ctx, func(q *dbq.Queries, _ *sql.Tx) error {
		now := time.Now().UTC()
		n, err := q.ReplaceEpubFile(ctx, dbq.ReplaceEpubFileParams{
			Path: rel, Size: newFile.Size, Sha256: newFile.Sha256, CreatedAt: now, BookID: oldID,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			if err := q.InsertBookFile(ctx, dbq.InsertBookFileParams{
				BookID: oldID, Format: "epub", Path: rel, Size: newFile.Size, Sha256: newFile.Sha256, CreatedAt: now,
			}); err != nil {
				return err
			}
		}
		if stale, err = q.DeleteKepubFile(ctx, oldID); err != nil {
			return err
		}
		if err := q.TouchBook(ctx, dbq.TouchBookParams{UpdatedAt: now, ID: oldID}); err != nil {
			return err
		}
		if newUUID, err = q.DeleteBookRow(ctx, newID); err != nil {
			return err
		}
		return prune(ctx, q)
	})
	if err != nil {
		os.Remove(filepath.Join(im.Paths.Root, rel))
		return err
	}
	if oldErr == nil && oldFile.Path != rel {
		os.Remove(filepath.Join(im.Paths.Root, oldFile.Path))
	}
	for _, p := range stale {
		os.Remove(filepath.Join(im.Paths.Root, p))
	}
	os.RemoveAll(filepath.Join(im.Paths.Books, newUUID))
	covers.Remove(im.Paths, newUUID)
	im.notify("removed", []int64{newID})
	im.notify("updated", []int64{oldID})
	return nil
}

func prune(ctx context.Context, q *dbq.Queries) error {
	if err := q.PruneAuthors(ctx); err != nil {
		return err
	}
	if err := q.PruneSeries(ctx); err != nil {
		return err
	}
	return q.PruneTags(ctx)
}
