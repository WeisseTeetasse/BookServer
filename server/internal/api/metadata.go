package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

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

// ---- details and covers set by hand (feat/edit-metadata) ----

func detailsOut(d hardcover.BookDetails) BookDetails {
	out := BookDetails{Edited: make([]BookDetailField, len(d.Edited))}
	for i, f := range d.Edited {
		out.Edited[i] = BookDetailField(f)
	}
	for _, x := range []struct {
		to   *BookDetailValues
		from hardcover.DetailValues
	}{{&out.Values, d.Values}, {&out.Automatic, d.Automatic}} {
		v := x.from
		*x.to = BookDetailValues{
			Title: &v.Title, Subtitle: strPtr(v.Subtitle), Authors: &v.Authors, Description: strPtr(v.Description),
			PublishedDate: strPtr(v.Published), Publisher: strPtr(v.Publisher), Language: strPtr(v.Language), Isbn: strPtr(v.ISBN),
		}
		if v.Authors == nil {
			x.to.Authors = &[]string{}
		}
		if v.Series != "" {
			x.to.Series = &BookSeriesPlace{Name: v.Series, Index: v.SeriesIndex}
		}
		if v.Pages > 0 {
			x.to.PageCount = &v.Pages
		}
	}
	return out
}

func (s *Server) GetBookDetails(ctx context.Context, req GetBookDetailsRequestObject) (GetBookDetailsResponseObject, error) {
	d, err := s.Hardcover.Details(ctx, req.BookId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetBookDetails404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetBookDetails200JSONResponse(detailsOut(d)), nil
}

func (s *Server) UpdateBookDetails(ctx context.Context, req UpdateBookDetailsRequestObject) (UpdateBookDetailsResponseObject, error) {
	var e hardcover.Edits
	var changed []string
	if v := req.Body.Set; v != nil {
		e = hardcover.Edits{
			Title: v.Title, Subtitle: v.Subtitle, Authors: v.Authors, Description: v.Description, Published: v.PublishedDate,
			Pages: v.PageCount, Publisher: v.Publisher, Language: v.Language, ISBN: v.Isbn,
		}
		if v.Series != nil {
			e.Series = &hardcover.SeriesEdit{Name: v.Series.Name, Index: v.Series.Index}
		}
		changed = e.Fields()
	}
	var reset []string
	if req.Body.Reset != nil {
		for _, f := range *req.Body.Reset {
			reset = append(reset, string(f))
		}
	}
	d, err := s.Hardcover.EditDetails(ctx, req.BookId, e, reset)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return UpdateBookDetails404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	case errors.Is(err, hardcover.ErrBadEdit):
		return UpdateBookDetails400JSONResponse{BadRequestJSONResponse(errBody("%v", err))}, nil
	case err != nil:
		return nil, err
	}
	slog.Info(fmt.Sprintf("You edited the details of %q.", d.Values.Title), "code", "HC-005", "book", req.BookId,
		"set", strings.Join(changed, ", "), "reset", strings.Join(reset, ", "))
	return UpdateBookDetails200JSONResponse(detailsOut(d)), nil
}

func (s *Server) ListBookCovers(ctx context.Context, req ListBookCoversRequestObject) (ListBookCoversResponseObject, error) {
	c, err := s.Hardcover.Covers(ctx, req.BookId)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ListBookCovers404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	case errors.Is(err, hardcover.ErrNoToken):
		return ListBookCovers409JSONResponse{hcNotConfigured()}, nil
	case err != nil && ctx.Err() == nil:
		return ListBookCovers502JSONResponse(errBody("%v", err)), nil
	case err != nil:
		return nil, err
	}
	out := ListBookCovers200JSONResponse{Choice: CoverSource(c.Choice), Linked: c.Linked, Items: make([]BookCoverOption, len(c.Options))}
	for i, o := range c.Options {
		out.Items[i] = BookCoverOption{
			Source: CoverSource(o.Source), Url: o.URL, Main: o.Main, Current: o.Current, Width: intPtr(o.Width), Height: intPtr(o.Height),
			Format: strPtr(o.Format), Language: strPtr(o.Language), Publisher: strPtr(o.Publisher), Year: strPtr(o.Year),
		}
		if o.EditionID != 0 {
			out.Items[i].EditionId = &o.EditionID
		}
		if o.Source == hardcover.CoverFile {
			out.Items[i].Url = fmt.Sprintf("/api/books/%d/cover?size=file", req.BookId)
		}
	}
	return out, nil
}

func (s *Server) SetBookCover(ctx context.Context, req SetBookCoverRequestObject) (SetBookCoverResponseObject, error) {
	url := ""
	if req.Body.ImageUrl != nil {
		url = *req.Body.ImageUrl
	}
	j, err := s.Hardcover.ChooseCover(ctx, req.BookId, string(req.Body.Source), url)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return SetBookCover404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	case errors.Is(err, hardcover.ErrBadEdit):
		return SetBookCover400JSONResponse{BadRequestJSONResponse(errBody("%v", err))}, nil
	case err != nil:
		return nil, err
	}
	slog.Info(fmt.Sprintf("You chose the cover of book %d: %s.", req.BookId, req.Body.Source), "code", "HC-006", "book", req.BookId, "url", url)
	return SetBookCover202JSONResponse(JobFromDB(j)), nil
}
