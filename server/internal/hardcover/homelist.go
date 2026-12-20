package hardcover

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"bookserver/internal/store/dbq"
)

// What a "Hardcover list" home widget shows (feat/hc-list-widget): one of the
// user's Hardcover lists or the Want to read status, from the cache that the
// Hardcover refresh keeps current.

// SourceWant is the key of the Want to read status as a widget source.
const SourceWant = "status:want"

// ListSource is something a list widget can show.
type ListSource struct {
	Key        string // SourceWant or "list:<id>"
	Kind       string // "status" or "list"
	Name       string
	BooksCount int
	Ranked     bool
	Own        bool
	ListID     int64
	URL        string
}

// ListSourceBook is one book of a source, in its order.
type ListSourceBook struct {
	Position int
	Book     BookView
}

// upNextLike finds the list an automatic widget shows. Display only: what may
// be changed on Hardcover is isUpNext (upnext.go).
var upNextLike = regexp.MustCompile(`(?i)up ?next`)

func listKey(id int64) string { return "list:" + strconv.FormatInt(id, 10) }

// ListSources returns Want to read and every cached list (own first, as the
// cache keeps them), and the key an empty source resolves to.
func (s *Service) ListSources(ctx context.Context) ([]ListSource, string, error) {
	var want int
	if err := s.Store.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM hc_user_books WHERE status = 'want'`).Scan(&want); err != nil {
		return nil, "", err
	}
	out := []ListSource{{Key: SourceWant, Kind: "status", Name: "Want to read", BooksCount: want, Own: true, URL: s.profileURL(ctx, "books/want-to-read")}}
	lists, err := s.Lists(ctx)
	if err != nil {
		return nil, "", err
	}
	// Own lists first; the cache order is kept within each group.
	sort.SliceStable(lists, func(i, j int) bool { return lists[i].Own && !lists[j].Own })
	for _, l := range lists {
		src := ListSource{
			Key: listKey(l.ID), Kind: "list", Name: l.Name, BooksCount: l.BooksCount,
			Ranked: l.Ranked, Own: l.Own, ListID: l.ID,
		}
		if l.Own && l.Slug != "" {
			src.URL = s.profileURL(ctx, "lists/"+l.Slug)
		}
		out = append(out, src)
	}
	return out, automaticSource(out), nil
}

// automaticSource is what a widget without a chosen source shows: a list
// called "Up next", else the first own list, else Want to read. This is what
// the "Up next" widget showed before it became the list widget.
func automaticSource(srcs []ListSource) string {
	for _, s := range srcs {
		if s.Kind == "list" && upNextLike.MatchString(s.Name) {
			return s.Key
		}
	}
	for _, s := range srcs {
		if s.Kind == "list" && s.Own {
			return s.Key
		}
	}
	for _, s := range srcs {
		if s.Kind == "list" {
			return s.Key
		}
	}
	return SourceWant
}

// ErrUnknownSource: the key names no list in the cache (deleted on Hardcover, or malformed).
var ErrUnknownSource = fmt.Errorf("unknown list source")

// ListSourceBooks returns the first limit books of a source (0: all; empty
// key: the automatic one), how many it has in all and how many of those are
// in the library. Only the returned books are read in full.
func (s *Service) ListSourceBooks(ctx context.Context, key string, limit int) (src ListSource, books []ListSourceBook, total, owned int, err error) {
	srcs, auto, err := s.ListSources(ctx)
	if err != nil {
		return ListSource{}, nil, 0, 0, err
	}
	if key == "" || key == "auto" {
		key = auto
	}
	for _, x := range srcs {
		if x.Key == key {
			src = x
		}
	}
	if src.Key == "" {
		return ListSource{}, nil, 0, 0, ErrUnknownSource
	}
	lim := int64(-1)
	if limit > 0 {
		lim = int64(limit)
	}
	var ids []int64
	var total64, owned64 int64
	if src.Kind == "status" {
		var t dbq.HCStatusTotalsRow
		if t, err = s.Store.RQ.HCStatusTotals(ctx, "want"); err == nil {
			total64, owned64 = t.Total, t.Owned
			ids, err = s.Store.RQ.HCStatusBookIDs(ctx, dbq.HCStatusBookIDsParams{Status: "want", Lim: lim})
		}
	} else {
		var t dbq.HCListTotalsRow
		if t, err = s.Store.RQ.HCListTotals(ctx, src.ListID); err == nil {
			total64, owned64 = t.Total, t.Owned
			ids, err = s.Store.RQ.HCListBookIDs(ctx, dbq.HCListBookIDsParams{ListID: src.ListID, Lim: lim})
		}
	}
	if err != nil {
		return ListSource{}, nil, 0, 0, err
	}
	if books, err = s.sourceBooks(ctx, ids); err != nil {
		return ListSource{}, nil, 0, 0, err
	}
	src.BooksCount = int(total64)
	return src, books, int(total64), int(owned64), nil
}

// sourceBooks reads the books with these ids, in this order. A book whose
// details are not fetched yet is there with its id only.
func (s *Service) sourceBooks(ctx context.Context, ids []int64) ([]ListSourceBook, error) {
	cached, err := s.cachedBooks(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]Book, len(cached))
	for _, b := range cached {
		byID[b.ID] = b
	}
	books := make([]Book, len(ids))
	for i, id := range ids {
		books[i] = byID[id]
		books[i].ID = id
	}
	views, err := s.views(ctx, books)
	if err != nil {
		return nil, err
	}
	out := make([]ListSourceBook, len(views))
	for i, v := range views {
		out[i] = ListSourceBook{Position: i + 1, Book: v}
	}
	return out, nil
}

// Connected reports whether a Hardcover token is set.
func (s *Service) Connected(ctx context.Context) bool {
	tok, err := s.setting(ctx, keyToken)
	return err == nil && tok != ""
}

// profileURL links into the user's profile on hardcover.app, when the user is known.
func (s *Service) profileURL(ctx context.Context, path string) string {
	v, err := s.setting(ctx, keyUser)
	if err != nil || v == "" {
		return ""
	}
	var u User
	if json.Unmarshal([]byte(v), &u) != nil || u.Username == "" {
		return ""
	}
	return "https://hardcover.app/@" + strings.TrimPrefix(u.Username, "@") + "/" + path
}
