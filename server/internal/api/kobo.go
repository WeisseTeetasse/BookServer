package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"bookserver/internal/kobo"
	"bookserver/internal/store"
)

// Kobo sync and KEPUBs (feat/kobo). The device protocol itself is served by
// internal/kobo under /kobo/; these endpoints manage it.

func (s *Server) koboDevice(d kobo.Device) KoboDevice {
	out := KoboDevice{
		Id: d.ID, Name: d.Name, ApiEndpoints: s.Kobo.Endpoints(d.Token), BookCount: d.BookCount,
		CreatedAt: d.CreatedAt, LastSyncAt: d.LastSyncAt, UserAgent: strPtr(d.UserAgent),
	}
	return out
}

func (s *Server) GetKoboStatus(ctx context.Context, _ GetKoboStatusRequestObject) (GetKoboStatusResponseObject, error) {
	st, err := s.Kobo.Settings(ctx)
	if err != nil {
		return nil, err
	}
	devs, err := s.Kobo.Devices(ctx)
	if err != nil {
		return nil, err
	}
	sum, err := s.Kepub.Summary(ctx)
	if err != nil {
		return nil, err
	}
	out := KoboStatus{
		Settings:   koboSettings(st),
		Devices:    make([]KoboDevice, len(devs)),
		SetupSteps: kobo.SetupSteps(),
	}
	for i, d := range devs {
		out.Devices[i] = s.koboDevice(d)
	}
	if out.WebHighlights, err = s.koboWebHighlights(ctx, st); err != nil {
		return nil, err
	}
	out.Kepub.Books, out.Kepub.Ready, out.Kepub.Pending = sum.Books, sum.Ready, sum.Pending
	out.Kepub.Failed = make([]struct {
		BookId int64  `json:"bookId"`
		Error  string `json:"error"`
		Title  string `json:"title"`
	}, len(sum.Failed))
	for i, f := range sum.Failed {
		out.Kepub.Failed[i].BookId, out.Kepub.Failed[i].Title, out.Kepub.Failed[i].Error = f.BookID, f.Title, f.Error
	}
	return GetKoboStatus200JSONResponse(out), nil
}

func koboSettings(st kobo.Settings) KoboSettings {
	reading, reread := int(st.ReadingMinutes), int(st.RereadMinutes)
	web := KoboSettingsWebHighlights(st.WebHighlights)
	out := KoboSettings{ProxyStore: st.ProxyStore, Highlights: &st.Highlights, ReadingMinutes: &reading, RereadMinutes: &reread, WebHighlights: &web}
	if st.WebHighlights == kobo.WebHighlightsBook {
		out.WebHighlightsBookId = &st.WebHighlightsBook
	}
	return out
}

func (s *Server) koboWebHighlights(ctx context.Context, st kobo.Settings) (KoboWebHighlights, error) {
	if s.Highlights == nil {
		return KoboWebHighlights{Books: []struct {
			BookId     int64  `json:"bookId"`
			Highlights int    `json:"highlights"`
			Title      string `json:"title"`
		}{}}, nil
	}
	sum, err := s.Highlights.KoboSummary(ctx, st.WebHighlightsBook)
	if err != nil {
		return KoboWebHighlights{}, err
	}
	stopped, err := s.Kobo.WebHighlightsStopped(ctx)
	if err != nil {
		return KoboWebHighlights{}, err
	}
	out := KoboWebHighlights{Waiting: sum.Waiting, Sent: sum.Sent, OnKobo: sum.OnKobo, Failed: sum.Failed,
		Problem: strPtr(sum.Problem), Stopped: strPtr(stopped)}
	out.Books = make([]struct {
		BookId     int64  `json:"bookId"`
		Highlights int    `json:"highlights"`
		Title      string `json:"title"`
	}, len(sum.Books))
	for i, b := range sum.Books {
		out.Books[i].BookId, out.Books[i].Title, out.Books[i].Highlights = b.ID, b.Title, b.Highlights
	}
	return out, nil
}

func (s *Server) SetKoboSettings(ctx context.Context, req SetKoboSettingsRequestObject) (SetKoboSettingsResponseObject, error) {
	if req.Body == nil {
		return nil, errors.New("missing body")
	}
	cur, err := s.Kobo.Settings(ctx)
	if err != nil {
		return nil, err
	}
	next := cur
	next.ProxyStore = req.Body.ProxyStore
	if req.Body.Highlights != nil {
		next.Highlights = *req.Body.Highlights
	}
	if n := req.Body.ReadingMinutes; n != nil {
		next.ReadingMinutes = int64(*n)
	}
	if n := req.Body.RereadMinutes; n != nil {
		next.RereadMinutes = int64(*n)
	}
	if w := req.Body.WebHighlights; w != nil {
		next.WebHighlights = string(*w)
	}
	if id := req.Body.WebHighlightsBookId; id != nil {
		next.WebHighlightsBook = *id
	}
	if next.WebHighlights != kobo.WebHighlightsBook {
		next.WebHighlightsBook = 0
	}
	if err := s.Kobo.SetSettings(ctx, next); errors.Is(err, kobo.ErrBadMinutes) || errors.Is(err, kobo.ErrBadWebHighlights) {
		return SetKoboSettings400JSONResponse{BadRequestJSONResponse(errBody("%v", err))}, nil
	} else if err != nil {
		return nil, err
	}
	if next.ReadingMinutes != cur.ReadingMinutes || next.RereadMinutes != cur.RereadMinutes {
		slog.Info(fmt.Sprintf("A book opened on a Kobo now counts as being read after %d min in a day; for a read one the question comes after %d min.",
			next.ReadingMinutes, next.RereadMinutes), "code", "KOB-008")
	}
	if next.Highlights != cur.Highlights {
		slog.Info(fmt.Sprintf("You turned Kobo highlight sync %s.", map[bool]string{true: "on", false: "off"}[next.Highlights]), "code", "KOB-007")
	}
	if next.WebHighlights != cur.WebHighlights || next.WebHighlightsBook != cur.WebHighlightsBook {
		slog.Info(map[string]string{
			kobo.WebHighlightsOff:  "Highlights made in the web reader no longer go to the Kobo.",
			kobo.WebHighlightsBook: "Highlights made in the web reader now go to the Kobo, for one book.",
			kobo.WebHighlightsAll:  "Highlights made in the web reader now go to the Kobo.",
		}[next.WebHighlights], "code", "KOB-009", "book", next.WebHighlightsBook)
	}
	if next.ProxyStore == cur.ProxyStore {
		// Another setting changed.
	} else if next.ProxyStore {
		slog.Info("You turned on passing Kobo store requests through BookServer.", "code", "KOB-001")
	} else {
		slog.Info("You turned off passing Kobo store requests through BookServer.", "code", "KOB-002")
	}
	s.Events.Publish("kobo", KoboEvent{What: KoboEventWhat("settings")})
	return SetKoboSettings200JSONResponse(koboSettings(next)), nil
}

func (s *Server) CreateKoboDevice(ctx context.Context, req CreateKoboDeviceRequestObject) (CreateKoboDeviceResponseObject, error) {
	name := ""
	if req.Body != nil && req.Body.Name != nil {
		name = *req.Body.Name
	}
	d, err := s.Kobo.CreateDevice(ctx, name)
	if err != nil {
		return nil, err
	}
	slog.Info(fmt.Sprintf("You added Kobo %q.", d.Name), "code", "KOB-003", "device", d.ID)
	s.NotifyKobo()
	return CreateKoboDevice201JSONResponse(s.koboDevice(d)), nil
}

func (s *Server) UpdateKoboDevice(ctx context.Context, req UpdateKoboDeviceRequestObject) (UpdateKoboDeviceResponseObject, error) {
	var u kobo.DeviceUpdate
	if b := req.Body; b != nil {
		u.Name = b.Name
	}
	d, err := s.Kobo.UpdateDevice(ctx, req.DeviceId, u)
	if errors.Is(err, kobo.ErrNotFound) {
		return UpdateKoboDevice404JSONResponse{NotFoundJSONResponse(errBody("Kobo %d not found", req.DeviceId))}, nil
	}
	if err != nil {
		return nil, err
	}
	slog.Info(fmt.Sprintf("You changed the settings of Kobo %q.", d.Name), "code", "KOB-004", "device", d.ID)
	s.NotifyKobo()
	return UpdateKoboDevice200JSONResponse(s.koboDevice(d)), nil
}

func (s *Server) DeleteKoboDevice(ctx context.Context, req DeleteKoboDeviceRequestObject) (DeleteKoboDeviceResponseObject, error) {
	err := s.Kobo.DeleteDevice(ctx, req.DeviceId)
	if errors.Is(err, kobo.ErrNotFound) {
		return DeleteKoboDevice404JSONResponse{NotFoundJSONResponse(errBody("Kobo %d not found", req.DeviceId))}, nil
	}
	if err != nil {
		return nil, err
	}
	slog.Info(fmt.Sprintf("You removed Kobo %d; its sync link no longer works.", req.DeviceId), "code", "KOB-005", "device", req.DeviceId)
	s.NotifyKobo()
	return DeleteKoboDevice204Response{}, nil
}

func (s *Server) ResetKoboDevice(ctx context.Context, req ResetKoboDeviceRequestObject) (ResetKoboDeviceResponseObject, error) {
	d, err := s.Kobo.ResetDevice(ctx, req.DeviceId)
	if errors.Is(err, kobo.ErrNotFound) {
		return ResetKoboDevice404JSONResponse{NotFoundJSONResponse(errBody("Kobo %d not found", req.DeviceId))}, nil
	}
	if err != nil {
		return nil, err
	}
	slog.Info(fmt.Sprintf("You reset Kobo %q; it gets every book again on its next sync.", d.Name), "code", "KOB-006", "device", d.ID)
	s.NotifyKobo()
	return ResetKoboDevice200JSONResponse(s.koboDevice(d)), nil
}

func (s *Server) ConvertKepubs(ctx context.Context, req ConvertKepubsRequestObject) (ConvertKepubsResponseObject, error) {
	force := req.Body != nil && req.Body.Force != nil && *req.Body.Force
	if err := s.Kepub.ConvertAll(ctx, force); err != nil {
		return nil, err
	}
	return ConvertKepubs202Response{}, nil
}

// NotifyKobo tells UIs that devices changed (also called by internal/kobo
// after a device synced).
func (s *Server) NotifyKobo() { s.Events.Publish("kobo", KoboEvent{What: KoboEventWhat("devices")}) }

func (s *Server) GetKoboActivity(ctx context.Context, req GetKoboActivityRequestObject) (GetKoboActivityResponseObject, error) {
	nBooks, nLog := 12, 15
	if req.Params.Books != nil {
		nBooks = *req.Params.Books
	}
	if req.Params.Log != nil {
		nLog = *req.Params.Log
	}
	out := KoboActivity{RecentBooks: []KoboSentBook{}, Log: []LogEntry{}}
	if nBooks > 0 {
		sent, err := s.Kobo.RecentlySent(ctx, nBooks)
		if err != nil {
			return nil, err
		}
		for _, b := range sent {
			e := KoboSentBook{
				Title: b.Title, DeviceId: b.DeviceID, DeviceName: b.DeviceName, SyncedAt: b.SyncedAt.UTC(),
				RemovedOnKobo: b.RemovedOnKobo, Waiting: b.Waiting, Authors: strPtr(b.Authors), CoverColor: strPtr(b.CoverColor),
			}
			if b.BookID != 0 {
				e.BookId = &b.BookID
				e.CoverUrl = coverURL(b.BookID, b.CoverVersion)
			}
			out.RecentBooks = append(out.RecentBooks, e)
		}
	}
	if nLog > 0 {
		// Info and up: the debug lines (every request a Kobo makes) would
		// push out what matters.
		rows, err := s.Store.ListLogs(ctx, store.LogQuery{MinLevel: int(slog.LevelInfo), Areas: []string{"kobo"}, Limit: nLog})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			out.Log = append(out.Log, logEntry(r))
		}
	}
	return GetKoboActivity200JSONResponse(out), nil
}
