package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"bookserver/internal/review"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// ---- review queue ----

func (s *Server) ListReviewItems(ctx context.Context, req ListReviewItemsRequestObject) (ListReviewItemsResponseObject, error) {
	limit := int64(100)
	if req.Params.Limit != nil {
		limit = int64(*req.Params.Limit)
	}
	var rows []dbq.ReviewItem
	var err error
	if req.Params.Kind != nil && *req.Params.Kind != "" {
		rows, err = s.Store.RQ.ListReviewItemsByKind(ctx, dbq.ListReviewItemsByKindParams{Kinds: strings.Split(*req.Params.Kind, ","), Limit: limit})
	} else {
		rows, err = s.Store.RQ.ListReviewItems(ctx, limit)
	}
	if err != nil {
		return nil, err
	}
	counts, err := s.reviewCounts(ctx)
	if err != nil {
		return nil, err
	}

	ids := []int64{}
	for _, r := range rows {
		ids = append(ids, r.BookID)
		if r.OtherBookID.Valid {
			ids = append(ids, r.OtherBookID.Int64)
		}
	}
	books := map[int64]BookSummary{}
	if len(ids) > 0 {
		items, _, err := s.Store.ListBooks(ctx, store.BookListQuery{IDs: ids, Limit: len(ids)})
		if err != nil {
			return nil, err
		}
		sums := make([]BookSummary, len(items))
		for i, it := range items {
			sums[i] = bookSummary(it)
		}
		if err := s.addPalettes(ctx, sums); err != nil {
			return nil, err
		}
		for _, b := range sums {
			books[b.Id] = b
		}
	}

	var dupIDs []int64
	for _, row := range rows {
		if row.Kind == "duplicate" && row.OtherBookID.Valid {
			dupIDs = append(dupIDs, row.BookID, row.OtherBookID.Int64)
		}
	}
	facts := map[int64]*EditionFacts{}
	if len(dupIDs) > 0 {
		js, err := json.Marshal(dupIDs)
		if err != nil {
			return nil, err
		}
		ed, err := s.Store.R.QueryContext(ctx, `SELECT b.id, b.hardcover_id IS NOT NULL,
 EXISTS(SELECT 1 FROM reading_states r WHERE r.book_id=b.id AND (r.status<>'want' OR r.progress IS NOT NULL OR r.rating IS NOT NULL OR r.started_at IS NOT NULL OR r.finished_at IS NOT NULL)),
 (SELECT count(*) FROM annotations a WHERE a.book_id=b.id AND a.purged=0),
 (SELECT count(*) FROM shelf_books x WHERE x.book_id=b.id)
 FROM books b WHERE b.id IN (SELECT value FROM json_each(?))`, string(js))
		if err != nil {
			return nil, err
		}
		defer ed.Close()
		for ed.Next() {
			var id int64
			f := &EditionFacts{}
			if err = ed.Scan(&id, &f.Linked, &f.Reading, &f.Highlights, &f.Shelves); err != nil {
				return nil, err
			}
			facts[id] = f
		}
		if err = ed.Err(); err != nil {
			return nil, err
		}
	}
	out := ListReviewItems200JSONResponse{Items: []ReviewItem{}, ByKind: counts.ByKind, Total: counts.Total}
	for _, r := range rows {
		b, ok := books[r.BookID]
		if !ok {
			continue
		}
		it := ReviewItem{Id: r.ID, Kind: r.Kind, Book: b, Actions: s.Review.Actions(r.Kind), CreatedAt: r.CreatedAt, Reason: strPtr(r.Reason)}
		if r.Kind == review.KindReread {
			l, err := s.Kobo.RereadLook(ctx, r.BookID)
			if err != nil {
				return nil, err
			}
			if l != nil {
				day, err := time.Parse(time.DateOnly, l.Day)
				if err != nil {
					return nil, err
				}
				it.Look = &RereadLook{Day: openapi_types.Date{Time: day}, Minutes: int(l.Minutes)}
			}
		}
		if r.OtherBookID.Valid {
			if o, ok := books[r.OtherBookID.Int64]; ok {
				it.OtherBook = &o
				if r.Kind == "duplicate" {
					it.Edition, it.OtherEdition = facts[r.BookID], facts[o.Id]
				}
			}
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

// GetReviewCounts is the queue's counts without its items, for the nav
// badge: no book summaries are loaded (PERF-06).
func (s *Server) GetReviewCounts(ctx context.Context, _ GetReviewCountsRequestObject) (GetReviewCountsResponseObject, error) {
	c, err := s.reviewCounts(ctx)
	if err != nil {
		return nil, err
	}
	return GetReviewCounts200JSONResponse(c), nil
}

func (s *Server) reviewCounts(ctx context.Context) (ReviewCounts, error) {
	rows, err := s.Store.RQ.CountReviewItems(ctx)
	if err != nil {
		return ReviewCounts{}, err
	}
	out := ReviewCounts{ByKind: map[string]int{}}
	for _, c := range rows {
		out.ByKind[c.Kind] = int(c.N)
		out.Total += int(c.N)
	}
	return out, nil
}

func (s *Server) ResolveReviewItem(ctx context.Context, req ResolveReviewItemRequestObject) (ResolveReviewItemResponseObject, error) {
	d := review.Decision{Action: req.Body.Action, Choice: req.Body.Choice}
	if req.Body.Seen != nil {
		d.Seen = make([]review.SeenValue, 0, len(*req.Body.Seen))
		for _, v := range *req.Body.Seen {
			d.Seen = append(d.Seen, review.SeenValue{Field: string(v.Field), Library: v.LibraryValue, Hardcover: v.HardcoverValue})
		}
	}
	kept, err := s.Review.Decide(ctx, req.ItemId, d)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ResolveReviewItem404JSONResponse{NotFoundJSONResponse(errBody("review item %d not found", req.ItemId))}, nil
	case errors.Is(err, review.ErrBadAction):
		return ResolveReviewItem400JSONResponse{BadRequestJSONResponse(errBody("%v", err))}, nil
	case errors.Is(err, review.ErrStale):
		return ResolveReviewItem409JSONResponse(errBody("%v", err)), nil
	case err != nil:
		return nil, err
	}
	out := ResolveReviewItem200JSONResponse{ItemId: req.ItemId}
	if kept != 0 {
		out.BookId = &kept
	}
	return out, nil
}

// NotifyReview publishes a `review` event.
func (s *Server) NotifyReview(action string, ids []int64) {
	s.Events.Publish("review", ReviewEvent{Action: ReviewEventAction(action), ItemIds: ids})
}

// bookSummary is the API shape of a library list row (ListBooks, review).
func bookSummary(it store.BookListItem) BookSummary {
	b := BookSummary{
		Id: it.ID, Uuid: parseUUID(it.UUID), Title: it.Title, AddedAt: it.AddedAt,
		Status:   ReadingStatus(it.Status),
		Progress: floatPtr(it.Progress), Rating: floatPtr(it.Rating),
		CoverUrl: coverURL(it.ID, it.CoverVersion), CoverColor: nullStrPtr(it.CoverColor),
		Authors: make([]AuthorRef, len(it.Authors)),
	}
	for k, a := range it.Authors {
		b.Authors[k] = AuthorRef{Id: a.ID, Name: a.Name}
	}
	if it.SeriesID.Valid {
		b.Series = &SeriesRef{Id: it.SeriesID.Int64, Name: it.SeriesName.String, Index: floatPtr(it.SeriesIndex)}
	}
	return b
}
