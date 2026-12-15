package api

import (
	"context"

	"bookserver/internal/palette"
)

// coverPalettes looks up the cover palettes of the given books (missing ones are absent).
func (s *Server) coverPalettes(ctx context.Context, ids []int64) (map[int64]*[]string, error) {
	out := map[int64]*[]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.Store.RQ.PalettesForBooks(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if c := palette.Decode(r.Colors); len(c) > 0 {
			out[r.BookID] = &c
		}
	}
	return out, nil
}

// addPalettes fills CoverPalette on a page of books.
func (s *Server) addPalettes(ctx context.Context, items []BookSummary) error {
	ids := make([]int64, len(items))
	for i, b := range items {
		ids[i] = b.Id
	}
	p, err := s.coverPalettes(ctx, ids)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].CoverPalette = p[items[i].Id]
	}
	return nil
}
