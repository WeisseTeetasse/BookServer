// Package api implements the HTTP API described in api/openapi.yaml.
// gen.go is generated from that file; handlers here only translate between
// HTTP and the feature packages, they hold no business logic of their own.
package api

import (
	"bookserver/internal/highlights"
	"bookserver/internal/home"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"bookserver/internal/config"
	"bookserver/internal/content"
	"bookserver/internal/events"
	"bookserver/internal/hardcover"
	"bookserver/internal/importer"
	"bookserver/internal/jobs"
	"bookserver/internal/kepub"
	"bookserver/internal/kobo"
	"bookserver/internal/logs"
	"bookserver/internal/reader"
	"bookserver/internal/review"
	"bookserver/internal/search"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

type Server struct {
	Store      *store.Store
	Jobs       *jobs.Manager
	Events     *events.Broker
	Importer   *importer.Importer
	Review     *review.Queue
	Hardcover  *hardcover.Service
	Kobo       *kobo.Service       // feat/kobo
	Kepub      *kepub.Service      // feat/kobo
	Home       *home.Service       // feat/widget-home
	Finder     *search.Service     // feat/search (Search is the handler)
	Content    *content.Service    // feat/search: text inside books
	Highlights *highlights.Service // feat/highlights
	Reader     *reader.Service     // feat/reader
	Log        *logs.Logger
	Paths      config.Paths
	Version    string
	StartedAt  time.Time

	// Closing is cancelled when the server starts shutting down, so open
	// event streams end instead of holding up the shutdown.
	Closing context.Context
}

var _ StrictServerInterface = (*Server)(nil)

func errBody(format string, a ...any) Error { return Error{Error: fmt.Sprintf(format, a...)} }

// ---- system ----

func (s *Server) GetHealth(ctx context.Context, _ GetHealthRequestObject) (GetHealthResponseObject, error) {
	return GetHealth200JSONResponse{Status: Ok, Version: s.Version, StartedAt: s.StartedAt, Time: time.Now().UTC()}, nil
}

// ---- jobs ----

func (s *Server) ListJobs(ctx context.Context, req ListJobsRequestObject) (ListJobsResponseObject, error) {
	limit := int64(50)
	if req.Params.Limit != nil {
		limit = int64(*req.Params.Limit)
	}
	var rows []dbq.Job
	var err error
	if req.Params.Status != nil && *req.Params.Status != "" {
		rows, err = s.Store.RQ.ListJobsByStatus(ctx, dbq.ListJobsByStatusParams{
			Statuses: strings.Split(*req.Params.Status, ","), Limit: limit,
		})
	} else {
		rows, err = s.Store.RQ.ListJobs(ctx, limit)
	}
	if err != nil {
		return nil, err
	}
	out := ListJobs200JSONResponse{Items: make([]Job, len(rows))}
	for i, j := range rows {
		out.Items[i] = JobFromDB(j)
	}
	return out, nil
}

func (s *Server) CreateJob(ctx context.Context, req CreateJobRequestObject) (CreateJobResponseObject, error) {
	var params any
	if req.Body.Params != nil {
		params = *req.Body.Params
	}
	title := ""
	if req.Body.Title != nil {
		title = *req.Body.Title
	}
	j, err := s.Jobs.Enqueue(ctx, req.Body.Kind, title, params)
	if errors.Is(err, jobs.ErrUnknownKind) {
		return CreateJob400JSONResponse{BadRequestJSONResponse(errBody("unknown job kind %q", req.Body.Kind))}, nil
	}
	if err != nil {
		return nil, err
	}
	return CreateJob202JSONResponse(JobFromDB(j)), nil
}

func (s *Server) GetJob(ctx context.Context, req GetJobRequestObject) (GetJobResponseObject, error) {
	j, err := s.Store.RQ.GetJob(ctx, req.JobId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetJob404JSONResponse{NotFoundJSONResponse(errBody("job %d not found", req.JobId))}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetJob200JSONResponse(JobFromDB(j)), nil
}

func (s *Server) CancelJob(ctx context.Context, req CancelJobRequestObject) (CancelJobResponseObject, error) {
	j, err := s.Jobs.Cancel(ctx, req.JobId)
	if errors.Is(err, sql.ErrNoRows) {
		return CancelJob404JSONResponse{NotFoundJSONResponse(errBody("job %d not found", req.JobId))}, nil
	}
	if err != nil {
		return nil, err
	}
	return CancelJob200JSONResponse(JobFromDB(j)), nil
}

// JobFromDB converts a job row to its API shape.
func JobFromDB(j dbq.Job) Job {
	out := Job{
		Id: j.ID, Kind: j.Kind, Status: JobStatus(j.Status), Progress: j.Progress, CreatedAt: j.CreatedAt,
		Title: strPtr(j.Title), Message: strPtr(j.Message),
		StartedAt: timePtr(j.StartedAt), FinishedAt: timePtr(j.FinishedAt),
	}
	if j.Error.Valid {
		out.Error = &j.Error.String
	}
	if m := jsonObject(j.Params); m != nil {
		out.Params = &m
	}
	if j.Result.Valid {
		if m := jsonObject(j.Result.String); m != nil {
			out.Result = &m
		}
	}
	return out
}

// ---- library ----

func (s *Server) ListBooks(ctx context.Context, req ListBooksRequestObject) (ListBooksResponseObject, error) {
	p := req.Params
	q := store.BookListQuery{Sort: "added", Desc: true, Limit: 200}
	if p.Q != nil {
		q.Q = *p.Q
	}
	if p.Sort != nil {
		q.Sort = string(*p.Sort)
		q.Desc = q.Sort == "added" // newest first by default, A-Z (or the shelf's order) otherwise
	}
	if p.Order != nil {
		q.Desc = *p.Order == ListBooksParamsOrderDesc
	}
	if p.Seed != nil {
		q.Seed = *p.Seed
	}
	if p.Status != nil {
		q.Status = string(*p.Status)
	}
	if p.AuthorId != nil {
		q.AuthorID = *p.AuthorId
	}
	if p.SeriesId != nil {
		q.SeriesID = *p.SeriesId
	}
	bookFilterParams(&q, p.ShelfId, p.MinRating, p.Language, p.AddedWithinDays, p.HardcoverListId)
	if p.Offset != nil {
		q.Offset = *p.Offset
	}
	if p.Limit != nil {
		q.Limit = *p.Limit
	}
	items, total, err := s.Store.ListBooks(ctx, q)
	if err != nil {
		return nil, err
	}
	out := ListBooks200JSONResponse{Items: make([]BookSummary, len(items)), Total: total, Offset: q.Offset}
	for i, it := range items {
		out.Items[i] = bookSummary(it)
	}
	if err := s.addPalettes(ctx, out.Items); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) GetBook(ctx context.Context, req GetBookRequestObject) (GetBookResponseObject, error) {
	r, err := s.Store.RQ.GetBook(ctx, req.BookId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetBook404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	}
	if err != nil {
		return nil, err
	}
	authors, err := s.Store.RQ.AuthorsForBooks(ctx, []int64{r.ID})
	if err != nil {
		return nil, err
	}
	tags, err := s.Store.RQ.TagsForBook(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	files, err := s.Store.RQ.FilesForBook(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	status := "want"
	if r.ReadingStatus.Valid {
		status = r.ReadingStatus.String
	}
	b := Book{
		Id: r.ID, Uuid: parseUUID(r.Uuid), Title: r.Title, AddedAt: r.AddedAt, UpdatedAt: &r.UpdatedAt,
		Status: ReadingStatus(status), Progress: floatPtr(r.Progress), Rating: floatPtr(r.Rating),
		StartedAt: timePtr(r.StartedAt), FinishedAt: timePtr(r.FinishedAt),
		CoverUrl: coverURL(r.ID, r.CoverVersion), CoverColor: nullStrPtr(r.CoverColor),
		Subtitle: nullStrPtr(r.Subtitle), Description: nullStrPtr(r.Description),
		Language: nullStrPtr(r.Language), Publisher: nullStrPtr(r.Publisher),
		PublishedDate: nullStrPtr(r.PublishedDate), Isbn: nullStrPtr(r.Isbn),
		Authors: make([]AuthorRef, len(authors)), Tags: &tags,
	}
	if r.PageCount.Valid {
		n := int(r.PageCount.Int64)
		b.PageCount = &n
	}
	if r.HardcoverID.Valid {
		b.HardcoverId = &r.HardcoverID.Int64
		var other bool
		if err := s.Store.R.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM secondary_editions WHERE book_id=?)", r.ID).Scan(&other); err != nil {
			return nil, err
		}
		if other {
			b.OtherEdition = &other
		}
	}
	if s.Hardcover != nil {
		src := MetadataSource(s.Hardcover.MetadataSource(ctx, r.ID))
		b.MetadataSource = &src
	}
	if r.SeriesID.Valid {
		b.Series = &SeriesRef{Id: r.SeriesID.Int64, Name: r.SeriesName.String, Index: floatPtr(r.SeriesIndex)}
	}
	for i, a := range authors {
		b.Authors[i] = AuthorRef{Id: a.ID, Name: a.Name}
	}
	fs := make([]BookFile, len(files))
	for i, f := range files {
		fs[i] = BookFile{Id: f.ID, Format: BookFileFormat(f.Format), Size: f.Size}
	}
	b.Files = &fs
	pal, err := s.coverPalettes(ctx, []int64{r.ID})
	if err != nil {
		return nil, err
	}
	b.CoverPalette = pal[r.ID]
	return GetBook200JSONResponse(b), nil
}

func coverURL(id, version int64) *string {
	if version == 0 {
		return nil
	}
	u := fmt.Sprintf("/api/books/%d/cover?v=%d", id, version)
	return &u
}

// ---- prefs ----

func (s *Server) GetPref(ctx context.Context, req GetPrefRequestObject) (GetPrefResponseObject, error) {
	p, err := s.Store.RQ.GetPref(ctx, req.Key)
	if errors.Is(err, sql.ErrNoRows) {
		return GetPref404JSONResponse{NotFoundJSONResponse(errBody("no pref %q", req.Key))}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetPref200JSONResponse(prefFromDB(p)), nil
}

func (s *Server) PutPref(ctx context.Context, req PutPrefRequestObject) (PutPrefResponseObject, error) {
	if req.Body == nil || req.Body.Value == nil {
		// Missing and null decode alike; neither is a value to keep.
		return PutPref400JSONResponse{BadRequestJSONResponse(errBody("value is required (any JSON but null)"))}, nil
	}
	raw, err := json.Marshal(req.Body.Value)
	if err != nil {
		return PutPref400JSONResponse{BadRequestJSONResponse(errBody("value is not JSON"))}, nil
	}
	if len(raw) > 1<<20 {
		return PutPref400JSONResponse{BadRequestJSONResponse(errBody("value larger than 1 MiB"))}, nil
	}
	p, err := s.Store.WQ.UpsertPref(ctx, dbq.UpsertPrefParams{Key: req.Key, Value: string(raw), UpdatedAt: time.Now().UTC()})
	if err != nil {
		return nil, err
	}
	s.Events.Publish("prefs", PrefsEvent{Key: p.Key})
	return PutPref200JSONResponse(prefFromDB(p)), nil
}

func prefFromDB(p dbq.Pref) Pref {
	var v any
	_ = json.Unmarshal([]byte(p.Value), &v)
	return Pref{Key: p.Key, Value: v, UpdatedAt: p.UpdatedAt}
}

// ---- helpers ----

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func nullStrPtr(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}

func floatPtr(f sql.NullFloat64) *float64 {
	if !f.Valid {
		return nil
	}
	return &f.Float64
}

func timePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

func parseUUID(s string) openapi_types.UUID {
	var u openapi_types.UUID
	_ = u.UnmarshalText([]byte(s))
	return u
}

func jsonObject(s string) map[string]any {
	var m map[string]any
	if json.Unmarshal([]byte(s), &m) != nil {
		return nil
	}
	return m
}

// ListJobTasks lists every task once (internal/jobs groups the runs).
func (s *Server) ListJobTasks(ctx context.Context, _ ListJobTasksRequestObject) (ListJobTasksResponseObject, error) {
	tasks, err := s.Jobs.Tasks(ctx)
	if err != nil {
		return nil, err
	}
	out := ListJobTasks200JSONResponse{Items: make([]JobTask, len(tasks))}
	for i, t := range tasks {
		jt := JobTask{
			Key: t.Key, Kind: t.Kind, Title: t.Title, Description: strPtr(t.Description),
			Recurring: t.Every != "", Every: strPtr(t.Every), Paused: strPtr(t.Paused),
			NextRunAt: t.NextRunAt, LastSuccessAt: t.LastSuccessAt, Runs: t.Runs, FailedRuns: t.Failed,
			Running: t.Running, Waiting: t.Waiting, WaitingFor: strPtr(t.WaitingFor),
		}
		if t.Active != nil {
			j := JobFromDB(*t.Active)
			jt.Active = &j
		}
		if t.LastRun != nil {
			j := JobFromDB(*t.LastRun)
			jt.LastRun = &j
		}
		jt.Recent = make([]struct {
			FinishedAt *time.Time `json:"finishedAt,omitempty"`
			Id         int64      `json:"id"`
			Status     JobStatus  `json:"status"`
		}, len(t.Recent))
		for k, r := range t.Recent {
			jt.Recent[k].Id, jt.Recent[k].Status, jt.Recent[k].FinishedAt = r.ID, JobStatus(r.Status), r.FinishedAt
		}
		out.Items[i] = jt
	}
	return out, nil
}

func intPtr(n int) *int {
	if n == 0 {
		return nil
	}
	return &n
}
