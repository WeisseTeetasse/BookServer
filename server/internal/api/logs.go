package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"bookserver/internal/logs"
	"bookserver/internal/store"
)

// ---- server log ----

func (s *Server) ListLogs(ctx context.Context, req ListLogsRequestObject) (ListLogsResponseObject, error) {
	p := req.Params
	q := store.LogQuery{MinLevel: int(slog.LevelDebug)}
	if p.Level != nil {
		if lvl, ok := logs.ParseLevel(string(*p.Level)); ok {
			q.MinLevel = int(lvl)
		}
	}
	if p.Area != nil && *p.Area != "" {
		q.Areas = strings.Split(*p.Area, ",")
	}
	if p.Q != nil {
		q.Text = *p.Q
	}
	if p.BookId != nil {
		q.BookID = *p.BookId
	}
	if p.JobId != nil {
		q.JobID = *p.JobId
	}
	if p.Before != nil {
		q.Before = *p.Before
	}
	if p.Limit != nil {
		q.Limit = *p.Limit
	}
	rows, err := s.Store.ListLogs(ctx, q)
	if err != nil {
		return nil, err
	}
	out := ListLogs200JSONResponse{Items: make([]LogEntry, len(rows)), Areas: make([]LogArea, len(logs.Areas))}
	for i, r := range rows {
		out.Items[i] = logEntry(r)
	}
	for i, a := range logs.Areas {
		out.Areas[i] = LogArea{Id: a.ID, Label: a.Label}
	}
	return out, nil
}

func (s *Server) logSettings() LogSettings {
	return LogSettings{
		Level:       LogLevel(logs.LevelName(s.Log.Level.Level())),
		KeepDays:    int(logs.KeepFor.Hours() / 24),
		ForcedDebug: s.Log.Forced,
	}
}

func (s *Server) GetLogSettings(ctx context.Context, _ GetLogSettingsRequestObject) (GetLogSettingsResponseObject, error) {
	return GetLogSettings200JSONResponse(s.logSettings()), nil
}

func (s *Server) UpdateLogSettings(ctx context.Context, req UpdateLogSettingsRequestObject) (UpdateLogSettingsResponseObject, error) {
	lvl, ok := logs.ParseLevel(string(req.Body.Level))
	if !ok {
		return UpdateLogSettings400JSONResponse{BadRequestJSONResponse(errBody("level must be debug, info, warn or error"))}, nil
	}
	if err := s.Log.SetLevel(ctx, s.Store, lvl); err != nil {
		return nil, err
	}
	return UpdateLogSettings200JSONResponse(s.logSettings()), nil
}

// NotifyLog publishes newly stored log entries as one `log` event. Pass it
// to Logger.Attach.
func (s *Server) NotifyLog(entries []logs.Entry) {
	ev := LogEvent{Items: make([]LogEntry, len(entries))}
	for i, e := range entries {
		le := LogEntry{
			Id: e.ID, At: e.At, Level: LogLevel(logs.LevelName(e.Level)), Area: e.Area,
			Code: e.Code, Message: e.Message, Details: e.Details,
		}
		if e.BookID != 0 {
			id := e.BookID
			le.BookId = &id
		}
		if e.JobID != 0 {
			id := e.JobID
			le.JobId = &id
		}
		ev.Items[i] = le
	}
	s.Events.Publish("log", ev)
}

// logEntry converts a stored log line to its API shape.
func logEntry(r store.LogRow) LogEntry {
	e := LogEntry{
		Id: r.ID, At: r.At.UTC(), Level: LogLevel(logs.LevelName(slog.Level(r.Level))),
		Area: r.Area, Code: r.Code, Message: r.Message, Details: map[string]string{},
	}
	_ = json.Unmarshal([]byte(r.Details), &e.Details)
	if r.BookID.Valid {
		e.BookId = &r.BookID.Int64
	}
	if r.JobID.Valid {
		e.JobId = &r.JobID.Int64
	}
	return e
}
