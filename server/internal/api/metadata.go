package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"bookserver/internal/hardcover"
)

// ---- Hardcover metadata on library books (feat/review) ----

func metadataSettingsOut(m hardcover.MetadataSettings) HardcoverMetadataSettings {
	return HardcoverMetadataSettings{
		Title: MetadataFieldMode(m.Title), Subtitle: MetadataFieldMode(m.Subtitle), Authors: MetadataFieldMode(m.Authors),
		Series: MetadataFieldMode(m.Series), Description: MetadataFieldMode(m.Description), Cover: MetadataFieldMode(m.Cover),
		Pages: MetadataFieldMode(m.Pages), Published: MetadataFieldMode(m.Published),
	}
}

func (s *Server) GetHardcoverMetadataSettings(ctx context.Context, _ GetHardcoverMetadataSettingsRequestObject) (GetHardcoverMetadataSettingsResponseObject, error) {
	return GetHardcoverMetadataSettings200JSONResponse(metadataSettingsOut(s.Hardcover.MetadataSettings(ctx))), nil
}

func (s *Server) SetHardcoverMetadataSettings(ctx context.Context, req SetHardcoverMetadataSettingsRequestObject) (SetHardcoverMetadataSettingsResponseObject, error) {
	b := req.Body
	m := hardcover.MetadataSettings{
		Title: hardcover.FieldMode(b.Title), Subtitle: hardcover.FieldMode(b.Subtitle), Authors: hardcover.FieldMode(b.Authors),
		Series: hardcover.FieldMode(b.Series), Description: hardcover.FieldMode(b.Description), Cover: hardcover.FieldMode(b.Cover),
		Pages: hardcover.FieldMode(b.Pages), Published: hardcover.FieldMode(b.Published),
	}
	if _, err := s.Hardcover.SetMetadataSettings(ctx, m); err != nil {
		if errors.Is(err, hardcover.ErrBadSettings) {
			return SetHardcoverMetadataSettings400JSONResponse{BadRequestJSONResponse(errBody("%v", err))}, nil
		}
		return nil, err
	}
	slog.Info("You changed which book details come from Hardcover.", "code", "HC-003",
		"title", b.Title, "subtitle", b.Subtitle, "authors", b.Authors, "series", b.Series, "description", b.Description,
		"cover", b.Cover, "pages", b.Pages, "published", b.Published)
	return SetHardcoverMetadataSettings200JSONResponse(metadataSettingsOut(s.Hardcover.MetadataSettings(ctx))), nil
}

func (s *Server) SetBookMetadataSource(ctx context.Context, req SetBookMetadataSourceRequestObject) (SetBookMetadataSourceResponseObject, error) {
	j, err := s.Hardcover.SetMetadataSource(ctx, req.BookId, string(req.Body.Source))
	if errors.Is(err, sql.ErrNoRows) {
		return SetBookMetadataSource404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	}
	if err != nil {
		return nil, err
	}
	slog.Info(fmt.Sprintf("You set book %d to show details from: %s.", req.BookId, req.Body.Source), "code", "HC-004", "book", req.BookId)
	return SetBookMetadataSource202JSONResponse(JobFromDB(j)), nil
}
