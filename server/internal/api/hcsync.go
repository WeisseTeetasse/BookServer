package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"bookserver/internal/hardcover"
)

// Hardcover two-way sync handlers: translation between HTTP and
// internal/hardcover (sync.go, syncsettings.go).

func syncSettingsOut(s hardcover.SyncSettings) HardcoverSyncSettings {
	return HardcoverSyncSettings{
		Enabled:             s.Enabled,
		Status:              s.Status,
		Progress:            s.Progress,
		Rating:              s.Rating,
		Dates:               s.Dates,
		Lists:               s.Lists,
		StatusFromHardcover: HardcoverSyncSettingsStatusFromHardcover(s.StatusFromHardcover),
		Conflicts:           s.Conflicts,
		Push:                HardcoverSyncSettingsPush(s.Push),
		BatchMinutes:        s.BatchMinutes,
		AddToHardcover:      s.AddToHardcover,
		HardcoverOnly:       HardcoverSyncSettingsHardcoverOnly(s.HardcoverOnly),
		LibraryOnly:         HardcoverSyncSettingsLibraryOnly(s.LibraryOnly),
	}
}

func syncSettingsIn(s HardcoverSyncSettings) hardcover.SyncSettings {
	return hardcover.SyncSettings{
		Enabled:             s.Enabled,
		Status:              string(s.Status),
		Progress:            string(s.Progress),
		Rating:              string(s.Rating),
		Dates:               string(s.Dates),
		Lists:               string(s.Lists),
		StatusFromHardcover: string(s.StatusFromHardcover),
		Conflicts:           string(s.Conflicts),
		Push:                string(s.Push),
		BatchMinutes:        s.BatchMinutes,
		AddToHardcover:      s.AddToHardcover,
		HardcoverOnly:       string(s.HardcoverOnly),
		LibraryOnly:         string(s.LibraryOnly),
	}
}

func syncChangeOut(c hardcover.SyncChange) HardcoverSyncChange {
	out := HardcoverSyncChange{
		BookId: c.BookID, HardcoverBookId: c.HCBookID, Title: c.Title,
		Field: HardcoverSyncField(c.Field), Direction: HardcoverSyncChangeDirection(c.Direction),
		From: c.From, To: c.To, Outcome: c.Outcome,
	}
	if c.Message != "" {
		m := c.Message
		out.Message = &m
	}
	return out
}

func (s *Server) GetHardcoverSync(ctx context.Context, _ GetHardcoverSyncRequestObject) (GetHardcoverSyncResponseObject, error) {
	v, err := s.Hardcover.SyncStatus(ctx)
	if err != nil {
		return nil, err
	}
	out := HardcoverSyncStatus{
		Settings: syncSettingsOut(v.Settings), Queued: v.Queued, Retrying: v.Retrying,
		Conflicts: v.Conflicts, Linked: v.Linked, HardcoverOnly: v.HardcoverOnly, LibraryOnly: v.LibraryOnly,
	}
	if v.LastError != "" {
		e := v.LastError
		out.LastError = &e
	}
	if v.RequestsLeft >= 0 {
		n := v.RequestsLeft
		out.RequestsLeft = &n
	}
	return GetHardcoverSync200JSONResponse(out), nil
}

func (s *Server) GetHardcoverSyncSettings(ctx context.Context, _ GetHardcoverSyncSettingsRequestObject) (GetHardcoverSyncSettingsResponseObject, error) {
	st, err := s.Hardcover.SyncSettings(ctx)
	if err != nil {
		return nil, err
	}
	return GetHardcoverSyncSettings200JSONResponse(syncSettingsOut(st)), nil
}

func (s *Server) SetHardcoverSyncSettings(ctx context.Context, req SetHardcoverSyncSettingsRequestObject) (SetHardcoverSyncSettingsResponseObject, error) {
	if req.Body == nil {
		return SetHardcoverSyncSettings400JSONResponse{BadRequestJSONResponse(errBody("missing body"))}, nil
	}
	st, err := s.Hardcover.SetSyncSettings(ctx, syncSettingsIn(*req.Body))
	if errors.Is(err, hardcover.ErrBadSyncSettings) {
		return SetHardcoverSyncSettings400JSONResponse{BadRequestJSONResponse(errBody("%v", err))}, nil
	}
	if err != nil {
		return nil, err
	}
	rules, _ := json.Marshal(req.Body)
	slog.Info("You changed the Hardcover sync rules.", "code", "HCS-001", "rules", string(rules))
	return SetHardcoverSyncSettings200JSONResponse(syncSettingsOut(st)), nil
}

func (s *Server) RunHardcoverSync(ctx context.Context, _ RunHardcoverSyncRequestObject) (RunHardcoverSyncResponseObject, error) {
	j, err := s.Hardcover.EnqueueSync(ctx)
	switch {
	case errors.Is(err, hardcover.ErrNoToken):
		return RunHardcoverSync409JSONResponse(errBody("no Hardcover token is set")), nil
	case errors.Is(err, hardcover.ErrSyncOff):
		return RunHardcoverSync409JSONResponse(errBody("two-way sync is turned off")), nil
	case err != nil:
		return nil, err
	}
	return RunHardcoverSync202JSONResponse(JobFromDB(j)), nil
}

func (s *Server) PreviewHardcoverSync(ctx context.Context, req PreviewHardcoverSyncRequestObject) (PreviewHardcoverSyncResponseObject, error) {
	var st *hardcover.SyncSettings
	if req.Body != nil {
		v := syncSettingsIn(*req.Body)
		if err := v.Validate(); err != nil {
			return PreviewHardcoverSync400JSONResponse{BadRequestJSONResponse(errBody("%v", err))}, nil
		}
		st = &v
	}
	cs, err := s.Hardcover.SyncPreview(ctx, st)
	if err != nil {
		return nil, err
	}
	items := make([]HardcoverSyncChange, 0, len(cs))
	for _, c := range cs {
		items = append(items, syncChangeOut(c))
	}
	return PreviewHardcoverSync200JSONResponse{Items: items}, nil
}

func (s *Server) ListHardcoverSyncLog(ctx context.Context, req ListHardcoverSyncLogRequestObject) (ListHardcoverSyncLogResponseObject, error) {
	var before int64
	limit := 100
	if req.Params.Before != nil {
		before = *req.Params.Before
	}
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	es, err := s.Hardcover.SyncLog(ctx, before, limit)
	if err != nil {
		return nil, err
	}
	items := make([]HardcoverSyncLogEntry, 0, len(es))
	for _, e := range es {
		items = append(items, HardcoverSyncLogEntry{Id: e.ID, At: e.At, Change: syncChangeOut(e.SyncChange)})
	}
	return ListHardcoverSyncLog200JSONResponse{Items: items}, nil
}

func (s *Server) ListHardcoverSyncConflicts(ctx context.Context, _ ListHardcoverSyncConflictsRequestObject) (ListHardcoverSyncConflictsResponseObject, error) {
	cs, err := s.Hardcover.Conflicts(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]HardcoverSyncConflict, 0, len(cs))
	for _, c := range cs {
		items = append(items, HardcoverSyncConflict{BookId: c.BookID, Title: c.Title, Field: HardcoverSyncField(c.Field),
			LibraryValue: c.LibraryValue, HardcoverValue: c.HardcoverValue, DetectedAt: c.DetectedAt})
	}
	return ListHardcoverSyncConflicts200JSONResponse{Items: items}, nil
}

func (s *Server) ListHardcoverOneSided(ctx context.Context, req ListHardcoverOneSidedRequestObject) (ListHardcoverOneSidedResponseObject, error) {
	limit := 500
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	hc, lib, err := s.Hardcover.OneSided(ctx, limit)
	if err != nil {
		return nil, err
	}
	conv := func(bs []hardcover.OneSidedBook) []HardcoverOneSidedBook {
		out := make([]HardcoverOneSidedBook, 0, len(bs))
		for _, b := range bs {
			o := HardcoverOneSidedBook{Title: b.Title, Authors: b.Authors, Status: b.Status}
			if b.BookID != 0 {
				id := b.BookID
				o.BookId = &id
			}
			if b.HCBookID != 0 {
				id := b.HCBookID
				o.HardcoverBookId = &id
			}
			if b.Match != "" {
				m := b.Match
				o.Match = &m
			}
			out = append(out, o)
		}
		return out
	}
	return ListHardcoverOneSided200JSONResponse{HardcoverOnly: conv(hc), LibraryOnly: conv(lib)}, nil
}
