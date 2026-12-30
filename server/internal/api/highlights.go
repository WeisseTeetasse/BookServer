package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"bookserver/internal/hardcover"
	"bookserver/internal/highlights"
	"bookserver/internal/kobo"
)

// Highlights, notes and bookmarks from the Kobo (feat/highlights). The Kobo
// sends them through its sync (internal/kobo/annotations.go); these
// endpoints show and manage them.

// convert copies a value into its API twin (same JSON shape).
func convert[T any](v any) T {
	var out T
	data, _ := json.Marshal(v)
	_ = json.Unmarshal(data, &out)
	return out
}

func (s *Server) ListHighlights(ctx context.Context, req ListHighlightsRequestObject) (ListHighlightsResponseObject, error) {
	p := req.Params
	q := highlights.Query{}
	if p.BookId != nil {
		q.BookID = *p.BookId
	}
	if p.Q != nil {
		q.Search = *p.Q
	}
	if p.Kinds != nil {
		for _, k := range *p.Kinds {
			q.Kinds = append(q.Kinds, string(k))
		}
	}
	q.Starred = p.Starred != nil && *p.Starred
	q.Trash = p.Trash != nil && *p.Trash
	if p.Sort != nil {
		q.Sort = string(*p.Sort)
	}
	if p.Limit != nil {
		q.Limit = *p.Limit
	}
	if p.Offset != nil {
		q.Offset = *p.Offset
	}
	items, total, err := s.Highlights.List(ctx, q)
	if err != nil {
		return nil, err
	}
	return ListHighlights200JSONResponse{Items: convert[[]Highlight](items), Total: total}, nil
}

func (s *Server) GetHighlightSummary(ctx context.Context, _ GetHighlightSummaryRequestObject) (GetHighlightSummaryResponseObject, error) {
	sum, err := s.Highlights.Summary(ctx)
	if err != nil {
		return nil, err
	}
	return GetHighlightSummary200JSONResponse(convert[HighlightSummary](sum)), nil
}

// GetHighlightsWidget is the home Highlights widget (feat/highlights-widget).
func (s *Server) GetHighlightsWidget(ctx context.Context, req GetHighlightsWidgetRequestObject) (GetHighlightsWidgetResponseObject, error) {
	p := req.Params
	q := highlights.WidgetQuery{}
	if p.Mode != nil {
		q.Mode = string(*p.Mode)
	}
	if p.Limit != nil {
		q.Limit = *p.Limit
	}
	q.Shuffle = p.Shuffle != nil && *p.Shuffle
	if p.Exclude != nil {
		q.Exclude = *p.Exclude
	}
	w, err := s.Highlights.Widget(ctx, q)
	if err != nil {
		return nil, err
	}
	return GetHighlightsWidget200JSONResponse(convert[HighlightsWidget](w)), nil
}

func (s *Server) GetHighlightSettings(ctx context.Context, _ GetHighlightSettingsRequestObject) (GetHighlightSettingsResponseObject, error) {
	st, err := s.Highlights.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return GetHighlightSettings200JSONResponse(convert[HighlightSettings](st)), nil
}

func (s *Server) SetHighlightSettings(ctx context.Context, req SetHighlightSettingsRequestObject) (SetHighlightSettingsResponseObject, error) {
	if req.Body == nil {
		return SetHighlightSettings400JSONResponse{BadRequestJSONResponse(errBody("missing body"))}, nil
	}
	st, err := s.Highlights.SetSettings(ctx, convert[highlights.Settings](*req.Body))
	if errors.Is(err, highlights.ErrBadSetting) {
		return SetHighlightSettings400JSONResponse{BadRequestJSONResponse(errBody("%v", err))}, nil
	}
	if err != nil {
		return nil, err
	}
	slog.Info(fmt.Sprintf("You changed the highlight settings: Hardcover quotes %s (%s).", st.HardcoverQuotes, st.HardcoverPrivacy), "code", "HIL-001")
	s.NotifyHighlights(nil)
	return SetHighlightSettings200JSONResponse(convert[HighlightSettings](st)), nil
}

func (s *Server) UpdateHighlight(ctx context.Context, req UpdateHighlightRequestObject) (UpdateHighlightResponseObject, error) {
	h, err := s.Highlights.Get(ctx, req.HighlightId)
	if req.Body != nil && req.Body.Starred != nil && err == nil {
		h, err = s.Highlights.SetStarred(ctx, req.HighlightId, *req.Body.Starred)
	}
	if errors.Is(err, highlights.ErrNotFound) {
		return UpdateHighlight404JSONResponse{NotFoundJSONResponse(errBody("highlight %d not found", req.HighlightId))}, nil
	}
	if err != nil {
		return nil, err
	}
	return UpdateHighlight200JSONResponse(convert[Highlight](h)), nil
}

func (s *Server) DeleteHighlight(ctx context.Context, req DeleteHighlightRequestObject) (DeleteHighlightResponseObject, error) {
	err := s.Highlights.Delete(ctx, req.HighlightId)
	if errors.Is(err, highlights.ErrNotFound) {
		return DeleteHighlight404JSONResponse{NotFoundJSONResponse(errBody("highlight %d not found", req.HighlightId))}, nil
	}
	if err != nil {
		return nil, err
	}
	return DeleteHighlight204Response{}, nil
}

func (s *Server) RestoreHighlight(ctx context.Context, req RestoreHighlightRequestObject) (RestoreHighlightResponseObject, error) {
	h, err := s.Highlights.Restore(ctx, req.HighlightId)
	if errors.Is(err, highlights.ErrNotFound) {
		return RestoreHighlight404JSONResponse{NotFoundJSONResponse(errBody("highlight %d not found", req.HighlightId))}, nil
	}
	if err != nil {
		return nil, err
	}
	return RestoreHighlight200JSONResponse(convert[Highlight](h)), nil
}

// SendHighlightToHardcover and RemoveHighlightFromHardcover: one highlight
// as a Hardcover quote, by hand (feat/highlight-send).
func (s *Server) SendHighlightToHardcover(ctx context.Context, req SendHighlightToHardcoverRequestObject) (SendHighlightToHardcoverResponseObject, error) {
	h, err := s.Highlights.SendToHardcover(hardcover.WithInteractive(ctx), req.HighlightId)
	switch {
	case err == nil:
		return SendHighlightToHardcover200JSONResponse(convert[Highlight](h)), nil
	case errors.Is(err, highlights.ErrNotFound):
		return SendHighlightToHardcover404JSONResponse{NotFoundJSONResponse(errBody("highlight %d not found", req.HighlightId))}, nil
	case errors.Is(err, highlights.ErrNoHardcover), errors.Is(err, highlights.ErrHardcoverPending),
		errors.Is(err, highlights.ErrNotLinked), errors.Is(err, highlights.ErrNotAQuote):
		return SendHighlightToHardcover409JSONResponse(errBody("%v", highlights.Reason(err))), nil
	}
	slog.Warn("Could not send a highlight to Hardcover", "code", "HIL-212", "highlight", req.HighlightId, "err", err)
	return SendHighlightToHardcover502JSONResponse(errBody("%s", hardcoverTrouble(err))), nil
}

func (s *Server) RemoveHighlightFromHardcover(ctx context.Context, req RemoveHighlightFromHardcoverRequestObject) (RemoveHighlightFromHardcoverResponseObject, error) {
	h, err := s.Highlights.RemoveFromHardcover(hardcover.WithInteractive(ctx), req.HighlightId)
	switch {
	case err == nil:
		return RemoveHighlightFromHardcover200JSONResponse(convert[Highlight](h)), nil
	case errors.Is(err, highlights.ErrNotFound):
		return RemoveHighlightFromHardcover404JSONResponse{NotFoundJSONResponse(errBody("highlight %d not found", req.HighlightId))}, nil
	case errors.Is(err, highlights.ErrNoHardcover), errors.Is(err, highlights.ErrHardcoverPending):
		return RemoveHighlightFromHardcover409JSONResponse(errBody("%v", highlights.Reason(err))), nil
	}
	slog.Warn("Could not remove a highlight from Hardcover", "code", "HIL-213", "highlight", req.HighlightId, "err", err)
	return RemoveHighlightFromHardcover502JSONResponse(errBody("%s", hardcoverTrouble(err))), nil
}

// hardcoverTrouble says in plain words why Hardcover did not do it.
func hardcoverTrouble(err error) string {
	var ge *hardcover.GraphQLError
	switch {
	case errors.Is(err, hardcover.ErrUnauthorized):
		return "Hardcover did not accept the token"
	case errors.Is(err, hardcover.ErrRateLimited), errors.Is(err, hardcover.ErrDailyQuota):
		return "Hardcover is taking no more requests right now; try again later"
	case errors.As(err, &ge):
		return "Hardcover refused it: " + strings.Join(ge.Messages, "; ")
	}
	return "Hardcover did not answer"
}

func (s *Server) ImportKoboHighlights(ctx context.Context, req ImportKoboHighlightsRequestObject) (ImportKoboHighlightsResponseObject, error) {
	bad := func(f string, a ...any) (ImportKoboHighlightsResponseObject, error) {
		return ImportKoboHighlights400JSONResponse{BadRequestJSONResponse(errBody(f, a...))}, nil
	}
	if req.Body == nil {
		return bad("send KoboReader.sqlite as multipart/form-data in a part named file")
	}
	tmp, err := os.CreateTemp(s.Paths.Tmp, "koboreader-*.sqlite")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	got := false
	for {
		part, err := req.Body.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			tmp.Close()
			return bad("could not read the upload: %v", err)
		}
		if part.FormName() != "file" || got {
			continue
		}
		if _, err := io.Copy(tmp, io.LimitReader(part, 2<<30)); err != nil {
			tmp.Close()
			return nil, err
		}
		got = true
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if !got {
		return bad("no file part in the upload")
	}
	res, err := s.Highlights.ImportKoboDB(ctx, tmp.Name())
	if errors.Is(err, highlights.ErrNotKoboDB) {
		return bad("%s is not a Kobo database: upload .kobo/KoboReader.sqlite from the Kobo", strings.TrimSuffix(filepath.Base(tmp.Name()), ".sqlite"))
	}
	if err != nil {
		return nil, err
	}
	out := convert[HighlightImportResult](res)
	if out.Sessions, err = kobo.ImportSessions(ctx, s.Store, tmp.Name()); err != nil {
		return nil, err
	}
	return ImportKoboHighlights200JSONResponse(out), nil
}

// NotifyHighlights publishes a `highlights` event (nil = any book).
func (s *Server) NotifyHighlights(bookIDs []int64) {
	if bookIDs == nil {
		bookIDs = []int64{}
	}
	s.Events.Publish("highlights", HighlightsEvent{BookIds: bookIDs})
}
