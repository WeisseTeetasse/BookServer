package api

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"

	"bookserver/internal/hardcover"
)

// Hardcover handlers: translation between HTTP and internal/hardcover.

func hcNotConfigured() HardcoverNotConfiguredJSONResponse {
	return HardcoverNotConfiguredJSONResponse(errBody("no Hardcover token is set"))
}

func (s *Server) GetHardcoverStatus(ctx context.Context, _ GetHardcoverStatusRequestObject) (GetHardcoverStatusResponseObject, error) {
	st, err := s.Hardcover.Status(ctx)
	if err != nil {
		return nil, err
	}
	return GetHardcoverStatus200JSONResponse(hcStatus(st)), nil
}

func (s *Server) SetHardcoverToken(ctx context.Context, req SetHardcoverTokenRequestObject) (SetHardcoverTokenResponseObject, error) {
	if strings.TrimSpace(hardcover.NormalizeToken(req.Body.Token)) == "" {
		return SetHardcoverToken400JSONResponse{BadRequestJSONResponse(errBody("token is empty"))}, nil
	}
	j, err := s.Hardcover.SetToken(ctx, req.Body.Token)
	if err != nil {
		return nil, err
	}
	slog.Info("You saved a new Hardcover API token; checking it and refreshing now.", "code", "HC-001", "job", j.ID)
	return SetHardcoverToken202JSONResponse(JobFromDB(j)), nil
}

func (s *Server) DeleteHardcoverToken(ctx context.Context, _ DeleteHardcoverTokenRequestObject) (DeleteHardcoverTokenResponseObject, error) {
	if err := s.Hardcover.ClearToken(ctx); err != nil {
		return nil, err
	}
	slog.Info("You removed the Hardcover API token; Hardcover sync is off until a new one is saved.", "code", "HC-002")
	st, err := s.Hardcover.Status(ctx)
	if err != nil {
		return nil, err
	}
	return DeleteHardcoverToken200JSONResponse(hcStatus(st)), nil
}

func (s *Server) RefreshHardcover(ctx context.Context, _ RefreshHardcoverRequestObject) (RefreshHardcoverResponseObject, error) {
	j, err := s.Hardcover.EnqueueRefresh(ctx, true)
	if errors.Is(err, hardcover.ErrNoToken) {
		return RefreshHardcover409JSONResponse{hcNotConfigured()}, nil
	}
	if err != nil {
		return nil, err
	}
	return RefreshHardcover202JSONResponse(JobFromDB(j)), nil
}

func (s *Server) ListHardcoverLists(ctx context.Context, _ ListHardcoverListsRequestObject) (ListHardcoverListsResponseObject, error) {
	lists, err := s.Hardcover.Lists(ctx)
	if err != nil {
		return nil, err
	}
	out := ListHardcoverLists200JSONResponse{Items: make([]HardcoverList, len(lists))}
	for i, l := range lists {
		out.Items[i] = hcList(l)
	}
	return out, nil
}

func (s *Server) GetHardcoverList(ctx context.Context, req GetHardcoverListRequestObject) (GetHardcoverListResponseObject, error) {
	l, entries, err := s.Hardcover.List(ctx, req.ListId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetHardcoverList404JSONResponse{NotFoundJSONResponse(errBody("Hardcover list %d not found", req.ListId))}, nil
	}
	if err != nil {
		return nil, err
	}
	hl := hcList(l)
	out := GetHardcoverList200JSONResponse{
		Id: hl.Id, Name: hl.Name, Slug: hl.Slug, Description: hl.Description, BooksCount: hl.BooksCount,
		Ranked: hl.Ranked, Own: hl.Own, UpdatedAt: hl.UpdatedAt,
		Books: make([]HardcoverListEntry, len(entries)),
	}
	var owned []int64
	for i, e := range entries {
		out.Books[i] = HardcoverListEntry{Position: e.Position, Book: hcBook(e.Book)}
		if len(e.Book.LibraryBookIDs) > 0 {
			owned = append(owned, e.Book.LibraryBookIDs[0])
		}
	}
	// The library's copy of each book, for its cover and link (feat/widget-home).
	books, err := s.summaries(ctx, owned)
	if err != nil {
		return nil, err
	}
	for i, e := range entries {
		if len(e.Book.LibraryBookIDs) > 0 {
			if b, ok := books[e.Book.LibraryBookIDs[0]]; ok {
				out.Books[i].LibraryBook = &b
			}
		}
	}
	return out, nil
}

func (s *Server) ListHardcoverUserBooks(ctx context.Context, req ListHardcoverUserBooksRequestObject) (ListHardcoverUserBooksResponseObject, error) {
	status := ""
	if req.Params.Status != nil {
		status = string(*req.Params.Status)
	}
	ubs, err := s.Hardcover.UserBooks(ctx, status)
	if err != nil {
		return nil, err
	}
	out := ListHardcoverUserBooks200JSONResponse{Items: make([]HardcoverUserBook, len(ubs))}
	for i, u := range ubs {
		out.Items[i] = HardcoverUserBook{
			Book: hcBook(u.Book), Status: HardcoverReadingStatus(u.Status),
			Rating: u.Rating, Progress: u.Progress, ProgressPages: u.ProgressPages,
			StartedAt: u.StartedAt, FinishedAt: u.FinishedAt, DateAdded: u.DateAdded, UpdatedAt: u.UpdatedAt,
		}
	}
	return out, nil
}

func (s *Server) GetHardcoverBook(ctx context.Context, req GetHardcoverBookRequestObject) (GetHardcoverBookResponseObject, error) {
	b, err := s.Hardcover.Book(ctx, req.HardcoverBookId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetHardcoverBook404JSONResponse{NotFoundJSONResponse(errBody("Hardcover book %d is not cached", req.HardcoverBookId))}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetHardcoverBook200JSONResponse(hcBook(b)), nil
}

func (s *Server) SearchHardcover(ctx context.Context, req SearchHardcoverRequestObject) (SearchHardcoverResponseObject, error) {
	page := 1
	if req.Params.Page != nil {
		page = *req.Params.Page
	}
	books, err := s.Hardcover.Search(ctx, req.Params.Q, page)
	switch {
	case errors.Is(err, hardcover.ErrNoToken):
		return SearchHardcover409JSONResponse{hcNotConfigured()}, nil
	case err != nil && ctx.Err() == nil:
		return SearchHardcover502JSONResponse(errBody("%v", err)), nil
	case err != nil:
		return nil, err
	}
	out := SearchHardcover200JSONResponse{Items: make([]HardcoverBook, len(books))}
	for i, b := range books {
		out.Items[i] = hcBook(b)
	}
	return out, nil
}

func (s *Server) ListHardcoverMatches(ctx context.Context, req ListHardcoverMatchesRequestObject) (ListHardcoverMatchesResponseObject, error) {
	states := []string{"review"}
	if p := req.Params.State; p != nil && *p != "" {
		states = strings.Split(*p, ",")
	}
	limit, offset := 50, 0
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	if req.Params.Offset != nil {
		offset = *req.Params.Offset
	}
	ms, err := s.Hardcover.Matches(ctx, states, limit, offset)
	if err != nil {
		return nil, err
	}
	st, err := s.Hardcover.Status(ctx)
	if err != nil {
		return nil, err
	}
	out := ListHardcoverMatches200JSONResponse{Items: make([]HardcoverMatch, len(ms)), Counts: hcCounts(st.Matches)}
	for i, m := range ms {
		out.Items[i] = hcMatch(m)
	}
	return out, nil
}

func (s *Server) RunHardcoverMatch(ctx context.Context, req RunHardcoverMatchRequestObject) (RunHardcoverMatchResponseObject, error) {
	p := hardcover.MatchParams{}
	if req.Body.BookIds != nil {
		p.BookIDs = *req.Body.BookIds
	}
	if req.Body.All != nil {
		p.All = *req.Body.All
	}
	if req.Body.Force != nil {
		p.Force = *req.Body.Force
	}
	if len(p.BookIDs) == 0 && !p.All {
		return RunHardcoverMatch400JSONResponse{BadRequestJSONResponse(errBody("give bookIds or all: true"))}, nil
	}
	j, err := s.Hardcover.EnqueueMatch(ctx, p)
	if errors.Is(err, hardcover.ErrNoToken) {
		return RunHardcoverMatch409JSONResponse{hcNotConfigured()}, nil
	}
	if err != nil {
		return nil, err
	}
	return RunHardcoverMatch202JSONResponse(JobFromDB(j)), nil
}

func (s *Server) GetHardcoverMatch(ctx context.Context, req GetHardcoverMatchRequestObject) (GetHardcoverMatchResponseObject, error) {
	m, err := s.Hardcover.Match(ctx, req.BookId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetHardcoverMatch404JSONResponse{NotFoundJSONResponse(errBody("book %d has not been matched", req.BookId))}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetHardcoverMatch200JSONResponse(hcMatch(m)), nil
}

func (s *Server) SetHardcoverMatch(ctx context.Context, req SetHardcoverMatchRequestObject) (SetHardcoverMatchResponseObject, error) {
	var id int64
	if req.Body.HardcoverBookId != nil {
		id = *req.Body.HardcoverBookId
	}
	removeOld := req.Body.RemoveOld != nil && *req.Body.RemoveOld
	res, err := s.Hardcover.ChangeMatch(ctx, req.BookId, id, removeOld)
	if errors.Is(err, sql.ErrNoRows) {
		return SetHardcoverMatch404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	}
	if err != nil {
		return nil, err
	}
	out := hcMatch(res.Match)
	if len(res.Restored) > 0 {
		r := make([]HardcoverMatchRestored, len(res.Restored))
		for i, f := range res.Restored {
			r[i] = HardcoverMatchRestored(f)
		}
		out.Restored = &r
	}
	if res.Removing {
		out.RemovingOld = &res.Removing
	}
	return SetHardcoverMatch200JSONResponse(out), nil
}

// ---- conversions ----

func hcStatus(st hardcover.Status) HardcoverStatus {
	out := HardcoverStatus{
		Configured: st.Configured, TokenRejected: st.TokenRejected, TokenHint: strPtr(st.TokenHint),
		LastRefreshAt: st.LastRefreshAt, LastError: strPtr(st.LastError), LastErrorAt: st.LastErrorAt,
		Counts: HardcoverCounts{Lists: st.Lists, UserBooks: st.UserBooks, Matches: hcCounts(st.Matches)},
	}
	if st.User != nil {
		out.User = &HardcoverUser{Id: st.User.ID, Username: st.User.Username}
	}
	if q := st.Quota; q.Known {
		hq := HardcoverQuota{DailyLimit: q.DailyLimit, DailyRemaining: q.DailyRemaining}
		if !q.DailyReset.IsZero() {
			t := q.DailyReset
			hq.DailyResetAt = &t
		}
		out.Quota = &hq
	}
	return out
}

func hcCounts(m map[string]int) HardcoverMatchCounts {
	return HardcoverMatchCounts{Auto: m["auto"], Review: m["review"], None: m["none"], Confirmed: m["confirmed"], Rejected: m["rejected"]}
}

func hcList(l hardcover.List) HardcoverList {
	return HardcoverList{
		Id: l.ID, Name: l.Name, Slug: strPtr(l.Slug), Description: strPtr(l.Description),
		BooksCount: l.BooksCount, Ranked: l.Ranked, Own: l.Own, UpdatedAt: l.UpdatedAt,
	}
}

func hcBook(b hardcover.BookView) HardcoverBook {
	out := HardcoverBook{
		Id: b.ID, Title: b.Title, Subtitle: strPtr(b.Subtitle), Authors: b.Authors,
		SeriesName: strPtr(b.SeriesName), SeriesPosition: b.SeriesPosition,
		ImageUrl: strPtr(b.ImageURL), Url: strPtr(b.URL()), Rating: b.Rating,
		Description: strPtr(b.Description), LibraryBookIds: b.LibraryBookIDs,
	}
	if out.Authors == nil {
		out.Authors = []string{}
	}
	if out.LibraryBookIds == nil {
		out.LibraryBookIds = []int64{}
	}
	if b.ReleaseYear > 0 {
		out.ReleaseYear = &b.ReleaseYear
	}
	if b.Pages > 0 {
		out.Pages = &b.Pages
	}
	if b.UsersCount > 0 {
		out.UsersCount = &b.UsersCount
	}
	if len(b.ISBNs) > 0 {
		out.Isbns = &b.ISBNs
	}
	return out
}

func hcMatch(m hardcover.MatchView) HardcoverMatch {
	out := HardcoverMatch{
		BookId: m.BookID, State: HardcoverMatchState(m.State), HardcoverBookId: m.HCBookID,
		Score: m.Score, Method: m.Method, UpdatedAt: m.UpdatedAt,
		Candidates: make([]HardcoverCandidate, len(m.Candidates)),
	}
	for i, c := range m.Candidates {
		reasons := c.Reasons
		if reasons == nil {
			reasons = []string{}
		}
		out.Candidates[i] = HardcoverCandidate{Book: hcBook(c.Book), Score: c.Score, Reasons: reasons, ByIsbn: c.ByISBN}
		if c.ISBNSource != "" {
			src := HardcoverCandidateIsbnSource(c.ISBNSource)
			out.Candidates[i].IsbnSource = &src
		}
	}
	if l := m.Linked; l != nil {
		out.Linked = &HardcoverLinkedShelf{Book: hcBook(l.Book), ShelfStatus: strPtr(l.Status), UpNext: l.UpNext}
	}
	return out
}
