package api

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"bookserver/internal/content"
	"bookserver/internal/search"
)

// ---- search (feat/search) ----

func (s *Server) Search(ctx context.Context, req SearchRequestObject) (SearchResponseObject, error) {
	kind, limit := "", 6
	if req.Params.Kind != nil {
		kind = string(*req.Params.Kind)
	}
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	res, err := s.Finder.Search(ctx, req.Params.Q, kind, limit)
	if err != nil {
		return nil, err
	}
	out := SearchResult{Query: res.Query, Groups: make([]SearchGroup, 0, len(res.Groups))}
	// Books need palettes like every other book list.
	var books []BookSummary
	for _, g := range res.Groups {
		for _, h := range g.Hits {
			if h.Book != nil {
				books = append(books, bookSummary(*h.Book))
			}
		}
	}
	if err := s.addPalettes(ctx, books); err != nil {
		return nil, err
	}
	bi := 0
	terms := search.Terms(req.Params.Q)
	for _, g := range res.Groups {
		og := SearchGroup{Kind: SearchKind(g.Kind), Total: g.Total, Items: make([]SearchHit, len(g.Hits))}
		for i, h := range g.Hits {
			oh := SearchHit{Kind: SearchKind(h.Kind), Score: h.Score}
			switch {
			case h.Book != nil:
				b := books[bi]
				bi++
				oh.Book = &b
				m := SearchHitMatched(h.Matched)
				oh.Matched = &m
				if h.Matched == "isbn" && h.Doc != nil {
					oh.Isbn = &h.Doc.ISBN
				}
				if h.Matched == "tag" && h.Doc != nil {
					var tags []string
					for _, t := range strings.Split(h.Doc.Tags, " · ") {
						if search.Score(strings.Join(terms, " "), t) > 0 || anyPrefix(terms, t) {
							tags = append(tags, t)
						}
					}
					oh.Tags = &tags
				}
			case h.Author != nil:
				a := authorFromStore(*h.Author)
				oh.Author = &a
			case h.Series != nil:
				se := seriesFromStore(*h.Series)
				oh.Series = &se
			case h.Shelf != nil:
				sh := shelfFromStore(*h.Shelf)
				oh.Shelf = &sh
			case h.Status != nil:
				oh.Status = &StatusShelf{Status: ReadingStatus(h.Status.Status), BookCount: h.Status.BookCount, Covers: coverRefs(h.Status.Covers)}
			case h.Setting != nil:
				st := h.Setting
				oh.Setting = &SettingInfo{Key: st.Key, Section: SettingInfoSection(st.Section), SectionLabel: st.SectionLabel,
					Label: st.Label, Description: st.Description}
			}
			og.Items[i] = oh
		}
		out.Groups = append(out.Groups, og)
	}
	return Search200JSONResponse(out), nil
}

func anyPrefix(terms []string, text string) bool {
	for _, w := range strings.Fields(search.Normalize(text)) {
		for _, t := range terms {
			if strings.HasPrefix(w, t) {
				return true
			}
		}
	}
	return false
}

func snippetsOut(ss []content.Snippet) []TextSnippet {
	out := make([]TextSnippet, len(ss))
	for i, sn := range ss {
		ts := TextSnippet{Page: sn.Page, Parts: make([]TextSnippetPart, len(sn.Parts))}
		if sn.Title != "" {
			t := sn.Title
			ts.Chapter = &t
		}
		if sn.File != "" {
			f, m := sn.File, sn.Match
			ts.File, ts.Match = &f, &m
		}
		for k, p := range sn.Parts {
			part := TextSnippetPart{Text: p.Text}
			if p.Hit {
				hit := true
				part.Hit = &hit
			}
			ts.Parts[k] = part
		}
		out[i] = ts
	}
	return out
}

func (s *Server) SearchText(ctx context.Context, req SearchTextRequestObject) (SearchTextResponseObject, error) {
	offset, limit := 0, 20
	if req.Params.Offset != nil {
		offset = max(*req.Params.Offset, 0)
	}
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	st, err := s.Content.Status(ctx)
	if err != nil {
		return nil, err
	}
	out := TextSearchResult{Query: req.Params.Q, Offset: offset, Items: []TextSearchBook{},
		Index: TextIndexStatus{Books: st.Books, Indexed: st.Indexed, Failed: st.Failed, Pages: st.Pages,
			TextBytes: st.Chars, SizeBytes: st.SizeBytes}}
	hits, total, err := s.Content.Search(ctx, req.Params.Q, offset, limit)
	if err != nil {
		return nil, err
	}
	out.Total = total
	ids := make([]int64, len(hits))
	for i, h := range hits {
		ids[i] = h.BookID
	}
	books, err := s.summaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, h := range hits {
		b, ok := books[h.BookID]
		if !ok {
			continue
		}
		out.Items = append(out.Items, TextSearchBook{Book: b, Chapters: h.Pages, Snippets: snippetsOut(h.Snippets)})
	}
	return SearchText200JSONResponse(out), nil
}

func (s *Server) SearchBookText(ctx context.Context, req SearchBookTextRequestObject) (SearchBookTextResponseObject, error) {
	if _, err := s.Store.RQ.GetBook(ctx, req.BookId); errors.Is(err, sql.ErrNoRows) {
		return SearchBookText404JSONResponse{NotFoundJSONResponse(errBody("book %d not found", req.BookId))}, nil
	} else if err != nil {
		return nil, err
	}
	limit := 200
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	indexed, err := s.Content.Indexed(ctx, req.BookId)
	if err != nil {
		return nil, err
	}
	ss, n, err := s.Content.SearchBook(ctx, req.BookId, req.Params.Q, limit)
	if err != nil {
		return nil, err
	}
	return SearchBookText200JSONResponse{Query: req.Params.Q, Indexed: indexed, Matches: n, Items: snippetsOut(ss)}, nil
}
