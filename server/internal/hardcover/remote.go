package hardcover

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The GraphQL we send. Hardcover's API is Hasura over Postgres and limits
// query depth (documented as 3), so every query stays shallow: lists and
// statuses carry only book ids, and book details come from one batched
// books query.
//
// Every query here was checked against the live API (2026-12-15);
// remote_live_test.go re-checks them:
// HARDCOVER_TOKEN=... go test ./internal/hardcover -run Live

const qMe = `query BookServerMe { me { id username } }`

const qMyLists = `query BookServerMyLists {
  me {
    lists(order_by: {updated_at: desc}) { id name slug description books_count ranked updated_at }
  }
}`

const qFollowedLists = `query BookServerFollowedLists($uid: Int!) {
  followed_lists(where: {user_id: {_eq: $uid}}) {
    list { id name slug description books_count ranked updated_at }
  }
}`

// Paged by id (keyset), not by offset: an entry added or removed while the
// pages are fetched would shift an offset and skip or repeat another entry
// (BS-34). The list order (position) is restored after fetching.
const qListBooks = `query BookServerListBooks($listId: Int!, $limit: Int!, $after: Int!) {
  list_books(where: {list_id: {_eq: $listId}, id: {_gt: $after}}, order_by: {id: asc}, limit: $limit) {
    id book_id position
  }
}`

// Paged by id (keyset), not by offset: a shelf entry removed while a full
// refresh pages through the shelf would shift the offset, skip an entry and
// make it look removed on Hardcover (BS-34).
const qUserBooks = `query BookServerUserBooks($uid: Int!, $limit: Int!, $after: Int!) {
  user_books(where: {user_id: {_eq: $uid}, id: {_gt: $after}}, order_by: {id: asc}, limit: $limit) {
    id book_id status_id rating date_added updated_at review_raw reviewed_at review_has_spoilers edition { id pages audio_seconds reading_format_id }
    user_book_reads(order_by: {id: desc}, limit: 3) { id started_at finished_at progress progress_pages progress_seconds edition { id pages audio_seconds reading_format_id } }
  }
}`

// Only statuses changed since a time (the quick 30-minute sync).
const qUserBooksSince = `query BookServerUserBooksSince($uid: Int!, $since: timestamptz!, $limit: Int!, $after: Int!) {
  user_books(where: {user_id: {_eq: $uid}, updated_at: {_gt: $since}, id: {_gt: $after}}, order_by: {id: asc}, limit: $limit) {
    id book_id status_id rating date_added updated_at review_raw reviewed_at review_has_spoilers edition { id pages audio_seconds reading_format_id }
    user_book_reads(order_by: {id: desc}, limit: 3) { id started_at finished_at progress progress_pages progress_seconds edition { id pages audio_seconds reading_format_id } }
  }
}`

const qBooks = `query BookServerBooks($ids: [Int!]!) {
  books(where: {id: {_in: $ids}}) {
    id canonical_id title subtitle slug release_year pages description rating users_count cached_tags
    image { url }
    contributions { contribution author { name } }
    book_series { position series { name } }
  }
}`

// Which of these books exist, and which were merged into another one.
const qLinks = `query BookServerLinks($ids: [Int!]!) {
  books(where: {id: {_in: $ids}}) { id canonical_id }
}`

const qEditionsByISBN = `query BookServerEditionsByISBN($isbns: [String!]!) {
  editions(where: {_or: [{isbn_13: {_in: $isbns}}, {isbn_10: {_in: $isbns}}]}, limit: 25) {
    id book_id isbn_13 isbn_10
  }
}`

// The most popular editions first; the API sends at most 100 rows.
const qCovers = `query BookServerCovers($id: Int!) {
  books(where: {id: {_eq: $id}}) { image { url width height } }
  editions(where: {book_id: {_eq: $id}, image_id: {_is_null: false}}, order_by: [{users_count: desc_nulls_last}, {id: asc}], limit: 100) {
    id release_date edition_format
    image { url width height }
    language { language code2 }
    publisher { name }
  }
}`

const qSearch = `query BookServerSearch($q: String!, $perPage: Int!, $page: Int!) {
  search(query: $q, query_type: "Book", per_page: $perPage, page: $page) { results }
}`

// User is the account the token belongs to.
type User struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

// Book is a Hardcover book, as much as one query told us.
type Book struct {
	ID             int64
	Title          string
	Subtitle       string
	Slug           string
	Authors        []string
	SeriesName     string
	SeriesPosition *float64
	ReleaseYear    int
	Pages          int
	ImageURL       string
	Description    string
	Rating         *float64
	UsersCount     int
	ISBNs          []string
	Genres, Moods  []string // as readers tag it, most used first
	Compilation    bool     // an omnibus / collection of several books
	CanonicalID    int64    // merged into this book (0: not merged)
	Complete       bool     // from the book itself: no subtitle, description, pages or series here means none on Hardcover
}

// URL is the book's page on hardcover.app.
func (b Book) URL() string {
	if b.Slug == "" {
		return ""
	}
	return "https://hardcover.app/books/" + b.Slug
}

type List struct {
	ID          int64
	Name        string
	Slug        string
	Description string
	BooksCount  int
	Ranked      bool
	Own         bool
	UpdatedAt   *time.Time
}

type ListEntry struct {
	BookID   int64
	Position int
}

// UserBook is the user's shelf entry for one book on Hardcover.
type UserBook struct {
	ID            int64
	BookID        int64
	Status        string // want, reading, read, paused, dnf, ignored
	Rating        *float64
	Progress      *float64 // 0..1
	ProgressPages *int
	ProgressSecs  *int // of an audiobook edition
	StartedAt     *time.Time
	FinishedAt    *time.Time
	DateAdded     *time.Time
	UpdatedAt     *time.Time
	ReadID        int64      // the read the dates and progress come from (0: none)
	EditionID     int64      // that read's edition (else the user book's)
	EditionPages  *int       // its pages
	EditionSecs   *int       // its length, an audiobook
	Audio         bool       // that edition is an audiobook
	Review        string     // the owner's review, plain text ("" = none)
	ReviewedAt    *time.Time // when it was written
	ReviewSpoiler bool
}

// Hardcover status ids.
var statusByID = map[int]string{1: "want", 2: "reading", 3: "read", 4: "paused", 5: "dnf", 6: "ignored"}

// StatusID is the Hardcover status id for one of our status names (0 if none).
func StatusID(status string) int {
	for id, s := range statusByID {
		if s == status {
			return id
		}
	}
	return 0
}

// Me returns the account the token belongs to; it doubles as a token check.
func (c *Client) Me(ctx context.Context) (User, error) {
	var out struct {
		Me json.RawMessage `json:"me"`
	}
	if err := c.Do(ctx, Interactive, "BookServerMe", qMe, nil, &out); err != nil {
		return User{}, err
	}
	var u User
	if err := decodeOne(out.Me, &u); err != nil {
		return User{}, err
	}
	if u.ID == 0 {
		return User{}, ErrUnauthorized
	}
	return u, nil
}

type rawList struct {
	ID          flexInt   `json:"id"`
	Name        string    `json:"name"`
	Slug        string    `json:"slug"`
	Description string    `json:"description"`
	BooksCount  flexInt   `json:"books_count"`
	Ranked      bool      `json:"ranked"`
	UpdatedAt   *flexTime `json:"updated_at"`
}

func (r rawList) list(own bool) List {
	return List{
		ID: int64(r.ID), Name: r.Name, Slug: r.Slug, Description: r.Description,
		BooksCount: int(r.BooksCount), Ranked: r.Ranked, Own: own, UpdatedAt: r.UpdatedAt.ptr(),
	}
}

// MyLists returns the lists the user owns, most recently changed first.
func (c *Client) MyLists(ctx context.Context) ([]List, error) {
	var out struct {
		Me json.RawMessage `json:"me"`
	}
	if err := c.Do(ctx, Background, "BookServerMyLists", qMyLists, nil, &out); err != nil {
		return nil, err
	}
	var me struct {
		Lists []rawList `json:"lists"`
	}
	if err := decodeOne(out.Me, &me); err != nil {
		return nil, err
	}
	lists := make([]List, len(me.Lists))
	for i, r := range me.Lists {
		lists[i] = r.list(true)
	}
	return lists, nil
}

// FollowedLists returns lists by other people that the user follows.
func (c *Client) FollowedLists(ctx context.Context, userID int64) ([]List, error) {
	var out struct {
		FollowedLists []struct {
			List *rawList `json:"list"`
		} `json:"followed_lists"`
	}
	if err := c.Do(ctx, Background, "BookServerFollowedLists", qFollowedLists, map[string]any{"uid": userID}, &out); err != nil {
		return nil, err
	}
	var lists []List
	for _, f := range out.FollowedLists {
		if f.List != nil {
			lists = append(lists, f.List.list(false))
		}
	}
	return lists, nil
}

const pageSize = 100

// ListBooks returns the books on a list in list order.
func (c *Client) ListBooks(ctx context.Context, listID int64) ([]ListEntry, error) {
	type entry struct {
		id int64
		ListEntry
	}
	var all []entry
	for after, page := int64(0), 0; ; page++ {
		var out struct {
			ListBooks []struct {
				ID       flexInt `json:"id"`
				BookID   flexInt `json:"book_id"`
				Position flexInt `json:"position"`
			} `json:"list_books"`
		}
		vars := map[string]any{"listId": listID, "limit": pageSize, "after": after}
		if err := c.Do(ctx, Background, "BookServerListBooks", qListBooks, vars, &out); err != nil {
			return nil, err
		}
		for _, lb := range out.ListBooks {
			all = append(all, entry{int64(lb.ID), ListEntry{BookID: int64(lb.BookID), Position: int(lb.Position)}})
			after = max(after, int64(lb.ID))
		}
		if len(out.ListBooks) < pageSize || page > 1000 {
			break
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Position != all[j].Position {
			return all[i].Position < all[j].Position
		}
		return all[i].id < all[j].id
	})
	out := make([]ListEntry, len(all))
	for i, e := range all {
		out[i] = e.ListEntry
	}
	return out, nil
}

// UserBooks returns the books on the user's Hardcover shelves: all of
// them, or with since set only those changed after it. progress (optional)
// is called after each page with the count so far.
func (c *Client) UserBooks(ctx context.Context, userID int64, since *time.Time, progress func(n int)) ([]UserBook, error) {
	var all []UserBook
	for after, page := int64(0), 0; ; page++ {
		var out struct {
			UserBooks []rawUserBook `json:"user_books"`
		}
		vars := map[string]any{"uid": userID, "limit": pageSize, "after": after}
		op, q := "BookServerUserBooks", qUserBooks
		if since != nil {
			op, q = "BookServerUserBooksSince", qUserBooksSince
			vars["since"] = since.UTC().Format(time.RFC3339Nano)
		}
		if err := c.Do(ctx, Background, op, q, vars, &out); err != nil {
			return nil, err
		}
		for _, r := range out.UserBooks {
			after = max(after, int64(r.ID))
			if ub, ok := r.userBook(); ok {
				all = append(all, ub)
			}
		}
		if progress != nil {
			progress(len(all))
		}
		if len(out.UserBooks) < pageSize || page > 10_000 {
			return all, nil
		}
	}
}

// Books fetches details for up to 100 book ids. Unknown ids are skipped.
func (c *Client) Books(ctx context.Context, prio Priority, ids []int64) ([]Book, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > 100 {
		return nil, fmt.Errorf("hardcover: at most 100 books per request")
	}
	var out struct {
		Books []struct {
			ID          flexInt  `json:"id"`
			CanonicalID flexInt  `json:"canonical_id"`
			Title       string   `json:"title"`
			Subtitle    string   `json:"subtitle"`
			Slug        string   `json:"slug"`
			ReleaseYear flexInt  `json:"release_year"`
			Pages       flexInt  `json:"pages"`
			Description string   `json:"description"`
			Rating      *flexNum `json:"rating"`
			UsersCount  flexInt  `json:"users_count"`
			Tags        rawTags  `json:"cached_tags"`
			Image       *struct {
				URL string `json:"url"`
			} `json:"image"`
			Contributions []struct {
				Contribution *string `json:"contribution"`
				Author       *struct {
					Name string `json:"name"`
				} `json:"author"`
			} `json:"contributions"`
			BookSeries []struct {
				Position *flexNum `json:"position"`
				Series   *struct {
					Name string `json:"name"`
				} `json:"series"`
			} `json:"book_series"`
		} `json:"books"`
	}
	if err := c.Do(ctx, prio, "BookServerBooks", qBooks, map[string]any{"ids": ids}, &out); err != nil {
		return nil, err
	}
	books := make([]Book, 0, len(out.Books))
	for _, r := range out.Books {
		b := Book{
			ID: int64(r.ID), Title: r.Title, Subtitle: r.Subtitle, Slug: r.Slug,
			ReleaseYear: int(r.ReleaseYear), Pages: int(r.Pages), Description: r.Description,
			Rating: r.Rating.ptr(), UsersCount: int(r.UsersCount), CanonicalID: int64(r.CanonicalID),
			Genres: r.Tags.top("Genre"), Moods: r.Tags.top("Mood"),
			Complete: r.CanonicalID == 0, // a merged one may have lost details with its editions
		}
		if r.Image != nil {
			b.ImageURL = r.Image.URL
		}
		// Main authors first: contributions with no role (or "Author");
		// fall back to everyone if none is marked that way.
		var main, others []string
		for _, ct := range r.Contributions {
			if ct.Author == nil || ct.Author.Name == "" {
				continue
			}
			if ct.Contribution == nil || *ct.Contribution == "" || strings.EqualFold(*ct.Contribution, "author") {
				main = append(main, ct.Author.Name)
			} else {
				others = append(others, ct.Author.Name)
			}
		}
		b.Authors = dedupe(main)
		if len(b.Authors) == 0 {
			b.Authors = dedupe(others)
		}
		for _, bs := range r.BookSeries {
			if bs.Series != nil && bs.Series.Name != "" {
				b.SeriesName, b.SeriesPosition = bs.Series.Name, bs.Position.ptr()
				if b.SeriesPosition != nil {
					break // prefer an entry with a position
				}
			}
		}
		books = append(books, b)
	}
	return books, nil
}

// rawTags is Hardcover's cached_tags: the tags of a book by kind.
type rawTags map[string][]struct {
	Tag   string  `json:"tag"`
	Count flexInt `json:"count"`
}

// UnmarshalJSON takes whatever is not an object of tags as no tags: they are
// an extra, and must not cost the rest of the book.
func (t *rawTags) UnmarshalJSON(b []byte) error {
	type plain rawTags
	var p plain
	if json.Unmarshal(b, &p) == nil {
		*t = rawTags(p)
	}
	return nil
}

// tagsKept is how many tags of a kind are kept per book: the later ones were
// given by one or two readers and say little.
const tagsKept = 6

// top returns the most used tags of a kind. Readers write the same tag in
// several ways ("sci-fi", "Science fiction"); those count together.
func (t rawTags) top(kind string) []string {
	counts := map[string]int{}
	names := []string{}
	for _, x := range t[kind] {
		name := strings.Join(strings.Fields(x.Tag), " ")
		if name == "" {
			continue
		}
		words := strings.Split(strings.ToLower(name), " ")
		for i, w := range words {
			if i == 0 || w != "and" && w != "of" && w != "the" {
				r := []rune(w)
				words[i] = strings.ToUpper(string(r[:1])) + string(r[1:])
			}
		}
		name = strings.Join(words, " ")
		if name == "Sci-fi" || name == "Scifi" {
			name = "Science Fiction"
		}
		if _, ok := counts[name]; !ok {
			names = append(names, name)
		}
		counts[name] += max(int(x.Count), 1)
	}
	sort.SliceStable(names, func(i, j int) bool { return counts[names[i]] > counts[names[j]] })
	return names[:min(len(names), tagsKept)]
}

// Links looks up to 100 books up by id: which exist, each with the book it
// was merged into (0: none). What is not in the answer is not there.
func (c *Client) Links(ctx context.Context, ids []int64) (map[int64]int64, error) {
	var out struct {
		Books []struct {
			ID          flexInt `json:"id"`
			CanonicalID flexInt `json:"canonical_id"`
		} `json:"books"`
	}
	if err := c.Do(ctx, Background, "BookServerLinks", qLinks, map[string]any{"ids": ids}, &out); err != nil {
		return nil, err
	}
	links := make(map[int64]int64, len(out.Books))
	for _, b := range out.Books {
		links[int64(b.ID)] = int64(b.CanonicalID)
	}
	return links, nil
}

// Cover is a cover picture on Hardcover's servers.
type Cover struct {
	URL           string
	Width, Height int
}

// EditionCover is an edition of a Hardcover book, for its cover.
type EditionCover struct {
	EditionID    int64
	Cover        Cover
	Format       string // "Paperback", "Kindle", "Audible", ... as Hardcover has it
	Language     string // "German"
	LanguageCode string // "de"
	Publisher    string
	Year         string
}

type rawImage struct {
	URL    string  `json:"url"`
	Width  flexInt `json:"width"`
	Height flexInt `json:"height"`
}

func (r *rawImage) cover() Cover {
	if r == nil {
		return Cover{}
	}
	return Cover{URL: r.URL, Width: int(r.Width), Height: int(r.Height)}
}

// Covers returns the cover Hardcover shows for a book and those of its
// editions, the most popular editions first (at most 100).
func (c *Client) Covers(ctx context.Context, prio Priority, bookID int64) (Cover, []EditionCover, error) {
	var out struct {
		Books []struct {
			Image *rawImage `json:"image"`
		} `json:"books"`
		Editions []struct {
			ID       flexInt   `json:"id"`
			Date     string    `json:"release_date"`
			Format   string    `json:"edition_format"`
			Image    *rawImage `json:"image"`
			Language *struct {
				Name string `json:"language"`
				Code string `json:"code2"`
			} `json:"language"`
			Publisher *struct {
				Name string `json:"name"`
			} `json:"publisher"`
		} `json:"editions"`
	}
	if err := c.Do(ctx, prio, "BookServerCovers", qCovers, map[string]any{"id": bookID}, &out); err != nil {
		return Cover{}, nil, err
	}
	var main Cover
	if len(out.Books) > 0 {
		main = out.Books[0].Image.cover()
	}
	editions := make([]EditionCover, 0, len(out.Editions))
	for _, r := range out.Editions {
		e := EditionCover{EditionID: int64(r.ID), Cover: r.Image.cover(), Format: r.Format}
		if len(r.Date) >= 4 {
			e.Year = r.Date[:4]
		}
		if r.Language != nil {
			e.Language, e.LanguageCode = r.Language.Name, strings.ToLower(r.Language.Code)
		}
		if r.Publisher != nil {
			e.Publisher = r.Publisher.Name
		}
		editions = append(editions, e)
	}
	return main, editions, nil
}

// BookIDsByISBN returns the Hardcover books that have an edition with one of
// these ISBNs (pass both ISBN-10 and ISBN-13 forms), in no particular order.
func (c *Client) BookIDsByISBN(ctx context.Context, prio Priority, isbns []string) ([]int64, error) {
	ids, _, err := c.BooksByISBN(ctx, prio, isbns)
	return ids, err
}

// BooksByISBN is BookIDsByISBN plus, per book, which of the ISBNs (as
// ISBN-13) its editions carry.
func (c *Client) BooksByISBN(ctx context.Context, prio Priority, isbns []string) ([]int64, map[int64][]string, error) {
	if len(isbns) == 0 {
		return nil, nil, nil
	}
	var out struct {
		Editions []struct {
			BookID flexInt `json:"book_id"`
			ISBN13 *string `json:"isbn_13"`
			ISBN10 *string `json:"isbn_10"`
		} `json:"editions"`
	}
	if err := c.Do(ctx, prio, "BookServerEditionsByISBN", qEditionsByISBN, map[string]any{"isbns": isbns}, &out); err != nil {
		return nil, nil, err
	}
	var ids []int64
	matched := map[int64][]string{}
	for _, e := range out.Editions {
		id := int64(e.BookID)
		if id == 0 {
			continue
		}
		if _, ok := matched[id]; !ok {
			ids = append(ids, id)
			matched[id] = nil
		}
		for _, x := range []*string{e.ISBN13, e.ISBN10} {
			if x != nil {
				if n := NormalizeISBN(*x); n != "" && !contains(matched[id], n) {
					matched[id] = append(matched[id], n)
				}
			}
		}
	}
	return ids, matched, nil
}

// SearchBooks runs Hardcover's book search. Results carry what the search
// index has (title, authors, ISBNs, series, year, cover), which is enough to
// show and score candidates without another request.
func (c *Client) SearchBooks(ctx context.Context, prio Priority, q string, page, perPage int) ([]Book, error) {
	var out struct {
		Search struct {
			Results json.RawMessage `json:"results"`
		} `json:"search"`
	}
	vars := map[string]any{"q": q, "page": max(page, 1), "perPage": min(max(perPage, 1), 25)}
	if err := c.Do(ctx, prio, "BookServerSearch", qSearch, vars, &out); err != nil {
		return nil, err
	}
	return parseSearchResults(out.Search.Results)
}

// parseSearchResults reads the search index answer. "results" is a JSON
// value (sometimes delivered as a JSON string) shaped like
// {"hits": [{"document": {...}}], "found": n}.
func parseSearchResults(raw json.RawMessage) ([]Book, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		raw = json.RawMessage(s)
	}
	var res struct {
		Hits []struct {
			Document map[string]any `json:"document"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("hardcover: search results: %w", err)
	}
	books := make([]Book, 0, len(res.Hits))
	for _, h := range res.Hits {
		d := h.Document
		b := Book{
			ID:          int64(num(d["id"])),
			Title:       str(d["title"]),
			Subtitle:    str(d["subtitle"]),
			Slug:        str(d["slug"]),
			Authors:     searchAuthors(d),
			ReleaseYear: int(num(d["release_year"])),
			Pages:       int(num(d["pages"])),
			Description: str(d["description"]),
			UsersCount:  int(num(d["users_count"])),
			ISBNs:       strs(d["isbns"]),
			Compilation: d["compilation"] == true,
		}
		if b.ID == 0 || b.Title == "" {
			continue
		}
		if r := num(d["rating"]); r > 0 {
			b.Rating = &r
		}
		if img, ok := d["image"].(map[string]any); ok {
			b.ImageURL = str(img["url"])
		}
		if fs, ok := d["featured_series"].(map[string]any); ok {
			if s, ok := fs["series"].(map[string]any); ok {
				b.SeriesName = str(s["name"])
			}
			if p, ok := fs["position"]; ok && p != nil {
				v := num(p)
				b.SeriesPosition = &v
			}
		}
		if b.SeriesName == "" {
			if names := strs(d["series_names"]); len(names) > 0 {
				b.SeriesName = names[0]
			}
		}
		books = append(books, b)
	}
	return books, nil
}

// searchAuthors prefers the authors (not editors, illustrators or
// translators, which Hardcover may also mark primary) and falls back to
// author_names.
func searchAuthors(d map[string]any) []string {
	var names []string
	if cs, ok := d["contributions"].([]any); ok {
		for _, c := range cs {
			m, _ := c.(map[string]any)
			a, _ := m["author"].(map[string]any)
			name := str(a["name"])
			role := str(m["contribution"])
			if name != "" && (role == "" || strings.EqualFold(role, "author")) {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		names = strs(d["author_names"])
	}
	return dedupe(names)
}

// ---- tolerant decoding helpers ----

// decodeOne decodes an object, or the first element of an array (Hasura
// returns some single-row fields such as "me" as arrays).
func decodeOne(raw json.RawMessage, v any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if raw[0] == '[' {
		var arr []json.RawMessage
		if err := json.Unmarshal(raw, &arr); err != nil {
			return err
		}
		if len(arr) == 0 {
			return nil
		}
		raw = arr[0]
	}
	return json.Unmarshal(raw, v)
}

// flexInt accepts 12, 12.0, "12" or null.
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	var n flexNum
	if err := n.UnmarshalJSON(b); err != nil {
		return err
	}
	*f = flexInt(n)
	return nil
}

// flexNum accepts numbers, numeric strings (Hasura "numeric") or null.
type flexNum float64

func (f *flexNum) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(bytes.TrimSpace(b)), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("not a number: %s", s)
	}
	*f = flexNum(v)
	return nil
}

func (f *flexNum) ptr() *float64 {
	if f == nil {
		return nil
	}
	v := float64(*f)
	return &v
}

// flexTime accepts RFC 3339 timestamps (with or without zone) and dates.
type flexTime struct{ time.Time }

var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999",
	"2006-01-02T15:04:05.999999999-07",
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999-07",
	"2006-01-02",
}

func (f *flexTime) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(bytes.TrimSpace(b)), `"`)
	if s == "" || s == "null" {
		return nil
	}
	for _, l := range timeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			f.Time = t.UTC()
			return nil
		}
	}
	return nil // unknown format: treat as absent rather than fail the page
}

func (f *flexTime) ptr() *time.Time {
	if f == nil || f.IsZero() {
		return nil
	}
	t := f.Time
	return &t
}

func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	case json.Number:
		f, _ := x.Float64()
		return f
	}
	return 0
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func strs(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s, ok := x.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := in[:0:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// ---- user books: decoding shared by the list and single fetches ----

type rawUserBook struct {
	ID         flexInt     `json:"id"`
	BookID     flexInt     `json:"book_id"`
	StatusID   flexInt     `json:"status_id"`
	Rating     *flexNum    `json:"rating"`
	DateAdded  *flexTime   `json:"date_added"`
	UpdatedAt  *flexTime   `json:"updated_at"`
	Review     *string     `json:"review_raw"`
	ReviewedAt *flexTime   `json:"reviewed_at"`
	Spoilers   *bool       `json:"review_has_spoilers"`
	Edition    *rawEdition `json:"edition"`
	Reads      []struct {
		ID            flexInt     `json:"id"`
		StartedAt     *flexTime   `json:"started_at"`
		FinishedAt    *flexTime   `json:"finished_at"`
		Progress      *flexNum    `json:"progress"`
		ProgressPages *flexNum    `json:"progress_pages"`
		ProgressSecs  *flexNum    `json:"progress_seconds"`
		Edition       *rawEdition `json:"edition"`
	} `json:"user_book_reads"`
}

type rawEdition struct {
	ID    flexInt  `json:"id"`
	Pages *flexNum `json:"pages"`
	Secs  *flexNum `json:"audio_seconds"`
	// 1 read, 2 listened, 3 both, 4 ebook (reading_formats, checked live 2026-12-30)
	Format flexInt `json:"reading_format_id"`
}

func (r rawUserBook) userBook() (UserBook, bool) {
	status, ok := statusByID[int(r.StatusID)]
	if !ok {
		return UserBook{}, false
	}
	ub := UserBook{
		ID: int64(r.ID), BookID: int64(r.BookID), Status: status,
		Rating: r.Rating.ptr(), DateAdded: r.DateAdded.ptr(), UpdatedAt: r.UpdatedAt.ptr(),
	}
	if ub.Rating != nil && *ub.Rating <= 0 {
		ub.Rating = nil // 0 means "no rating"
	}
	if r.Review != nil {
		ub.Review = strings.TrimSpace(*r.Review)
	}
	if ub.Review != "" {
		ub.ReviewedAt = r.ReviewedAt.ptr()
		ub.ReviewSpoiler = r.Spoilers != nil && *r.Spoilers
	}
	pages := func(p *flexNum) *int {
		if v := p.ptr(); v != nil && *v > 0 {
			n := int(*v)
			return &n
		}
		return nil
	}
	edition := r.Edition
	if len(r.Reads) > 0 {
		// The newest read, unless an older one is still open.
		rd := r.Reads[0]
		for _, x := range r.Reads {
			if x.FinishedAt.ptr() == nil {
				rd = x
				break
			}
		}
		ub.ReadID = int64(rd.ID)
		ub.StartedAt, ub.FinishedAt = rd.StartedAt.ptr(), rd.FinishedAt.ptr()
		if p := rd.Progress.ptr(); p != nil {
			v := *p / 100 // Hardcover reports percent (0..100)
			v = min(max(v, 0), 1)
			ub.Progress = &v
		}
		ub.ProgressPages = pages(rd.ProgressPages)
		ub.ProgressSecs = pages(rd.ProgressSecs)
		if rd.Edition != nil {
			edition = rd.Edition
		}
	}
	if edition != nil {
		ub.EditionID, ub.EditionPages, ub.EditionSecs = int64(edition.ID), pages(edition.Pages), pages(edition.Secs)
		ub.Audio = edition.Format == 2 || edition.Format == 0 && ub.EditionSecs != nil && ub.EditionPages == nil
	}
	return ub, true
}

// ---- writes (two-way sync) ----
//
// Checked live on the test account (2026-12-15):
//   - Setting status 2 (reading) creates a read started today; status 3
//     (read) finishes the open read today with progress 100.
//   - A read's progress is computed from progress_pages and the edition's
//     page count; setting progress directly is ignored. progress_pages is
//     dropped without an error when the edition has no pages; an audiobook
//     edition with a length takes progress_seconds (checked 2026-12-20).
//   - A read's edition_id changes the shelf entry's edition too; changing it
//     back keeps the read's progress (checked 2026-12-20).
//   - Changing a read bumps user_books.updated_at, so the quick sync sees it.
//   - rating: null clears the rating.
//
// Reviews, checked live 2026-12-19: review_markdown sets the review (it is
// read as Markdown; line breaks stay) and review_raw gives it back as plain
// text. An empty or null review_markdown is ignored; only a review_slate
// with one empty paragraph clears a review. A rating sent later keeps it.

const qUserBookByID = `query BookServerUserBook($id: Int!) {
  user_books(where: {id: {_eq: $id}}) {
    id book_id status_id rating date_added updated_at review_raw reviewed_at review_has_spoilers edition { id pages audio_seconds reading_format_id }
    user_book_reads(order_by: {id: desc}, limit: 3) { id started_at finished_at progress progress_pages progress_seconds edition { id pages audio_seconds reading_format_id } }
  }
}`

const qUserBookByBook = `query BookServerUserBookByBook($uid: Int!, $bookId: Int!) {
  user_books(where: {user_id: {_eq: $uid}, book_id: {_eq: $bookId}}) {
    id book_id status_id rating date_added updated_at review_raw reviewed_at review_has_spoilers edition { id pages audio_seconds reading_format_id }
    user_book_reads(order_by: {id: desc}, limit: 3) { id started_at finished_at progress progress_pages progress_seconds edition { id pages audio_seconds reading_format_id } }
  }
}`

const mInsertUserBook = `mutation BookServerInsertUserBook($object: UserBookCreateInput!) {
  insert_user_book(object: $object) { id error }
}`

const mUpdateUserBook = `mutation BookServerUpdateUserBook($id: Int!, $object: UserBookUpdateInput!) {
  update_user_book(id: $id, object: $object) { id error }
}`

const mDeleteUserBook = `mutation BookServerDeleteUserBook($id: Int!) {
  delete_user_book(id: $id) { id }
}`

const mInsertUserBookRead = `mutation BookServerInsertRead($ubId: Int!, $read: DatesReadInput!) {
  insert_user_book_read(user_book_id: $ubId, user_book_read: $read) { id error }
}`

const mUpdateUserBookRead = `mutation BookServerUpdateRead($id: Int!, $read: DatesReadInput!) {
  update_user_book_read(id: $id, object: $read) { id error }
}`

type writeResult struct {
	ID    *flexInt `json:"id"`
	Error *string  `json:"error"`
}

func (w writeResult) check(what string) (int64, error) {
	if w.Error != nil && *w.Error != "" {
		return 0, fmt.Errorf("hardcover: %s: %s", what, *w.Error)
	}
	if w.ID == nil {
		return 0, nil
	}
	return int64(*w.ID), nil
}

// UserBook fetches one shelf entry by its id (found false if it is gone).
func (c *Client) UserBook(ctx context.Context, id int64) (UserBook, bool, error) {
	var out struct {
		UserBooks []rawUserBook `json:"user_books"`
	}
	if err := c.Do(ctx, Background, "BookServerUserBook", qUserBookByID, map[string]any{"id": id}, &out); err != nil {
		return UserBook{}, false, err
	}
	for _, r := range out.UserBooks {
		ub, ok := r.userBook()
		return ub, ok, nil
	}
	return UserBook{}, false, nil
}

// UserBookForBook fetches the user's shelf entry for a Hardcover book.
func (c *Client) UserBookForBook(ctx context.Context, userID, bookID int64) (UserBook, bool, error) {
	var out struct {
		UserBooks []rawUserBook `json:"user_books"`
	}
	if err := c.Do(ctx, Background, "BookServerUserBookByBook", qUserBookByBook,
		map[string]any{"uid": userID, "bookId": bookID}, &out); err != nil {
		return UserBook{}, false, err
	}
	for _, r := range out.UserBooks {
		ub, ok := r.userBook()
		return ub, ok, nil
	}
	return UserBook{}, false, nil
}

// InsertUserBook puts a book on the user's shelf. object holds
// UserBookCreateInput fields besides book_id (status_id, rating, ...).
func (c *Client) InsertUserBook(ctx context.Context, bookID int64, object map[string]any) (int64, error) {
	obj := map[string]any{"book_id": bookID}
	for k, v := range object {
		obj[k] = v
	}
	var out struct {
		R writeResult `json:"insert_user_book"`
	}
	if err := c.Do(ctx, Background, "BookServerInsertUserBook", mInsertUserBook, map[string]any{"object": obj}, &out); err != nil {
		return 0, err
	}
	return out.R.check("add book")
}

// UpdateUserBook changes UserBookUpdateInput fields (status_id, rating, ...).
func (c *Client) UpdateUserBook(ctx context.Context, id int64, object map[string]any) error {
	var out struct {
		R writeResult `json:"update_user_book"`
	}
	if err := c.Do(ctx, Background, "BookServerUpdateUserBook", mUpdateUserBook, map[string]any{"id": id, "object": object}, &out); err != nil {
		return err
	}
	_, err := out.R.check("update book")
	return err
}

// DeleteUserBook removes a book from the user's shelves (with its reads).
func (c *Client) DeleteUserBook(ctx context.Context, id int64) error {
	var out struct {
		R struct {
			ID *flexInt `json:"id"`
		} `json:"delete_user_book"`
	}
	if err := c.DoOnce(ctx, Background, "BookServerDeleteUserBook", mDeleteUserBook, map[string]any{"id": id}, &out); err != nil {
		return err
	}
	if out.R.ID == nil || int64(*out.R.ID) != id {
		return fmt.Errorf("hardcover: unconfirmed shelf removal")
	}
	return nil
}

// InsertUserBookRead adds a read (DatesReadInput: started_at, finished_at
// as YYYY-MM-DD, progress_pages, edition_id). It is sent once: after a lost
// answer Hardcover may have added it already, and the sync looks at the
// entry again before adding a read (BS-22).
func (c *Client) InsertUserBookRead(ctx context.Context, userBookID int64, read map[string]any) (int64, error) {
	var out struct {
		R writeResult `json:"insert_user_book_read"`
	}
	if err := c.DoOnce(ctx, Background, "BookServerInsertRead", mInsertUserBookRead, map[string]any{"ubId": userBookID, "read": read}, &out); err != nil {
		return 0, err
	}
	return out.R.check("add read")
}

const qPagedEdition = `query BookServerPagedEdition($bookId: Int!) {
  editions(where: {book_id: {_eq: $bookId}, pages: {_gt: 0}}, order_by: [{users_count: desc}, {id: asc}], limit: 1) { id pages }
}`

// PagedEdition is the most used edition of a book that has a page count (id
// 0: none).
func (c *Client) PagedEdition(ctx context.Context, bookID int64) (id int64, pages int, err error) {
	var out struct {
		Editions []rawEdition `json:"editions"`
	}
	if err := c.Do(ctx, Background, "BookServerPagedEdition", qPagedEdition, map[string]any{"bookId": bookID}, &out); err != nil {
		return 0, 0, err
	}
	for _, e := range out.Editions {
		if p := e.Pages.ptr(); p != nil && *p > 0 {
			return int64(e.ID), int(*p), nil
		}
	}
	return 0, 0, nil
}

// UpdateUserBookRead changes a read.
func (c *Client) UpdateUserBookRead(ctx context.Context, readID int64, read map[string]any) error {
	var out struct {
		R writeResult `json:"update_user_book_read"`
	}
	if err := c.Do(ctx, Background, "BookServerUpdateRead", mUpdateUserBookRead, map[string]any{"id": readID, "read": read}, &out); err != nil {
		return err
	}
	_, err := out.R.check("update read")
	return err
}

// hardcoverSlug is the book's slug in a hardcover.app book link
// (https://hardcover.app/books/echoes-1998, with or without the scheme, and
// with any edition or page after it), or "".
func hardcoverSlug(q string) string {
	q = strings.TrimSpace(q)
	for _, p := range []string{"https://", "http://"} {
		q = strings.TrimPrefix(q, p)
	}
	q = strings.TrimPrefix(q, "www.")
	rest, ok := strings.CutPrefix(q, "hardcover.app/books/")
	if !ok {
		return ""
	}
	slug, _, _ := strings.Cut(rest, "/")
	slug, _, _ = strings.Cut(slug, "?")
	slug, _, _ = strings.Cut(slug, "#")
	return slug
}

const qBookBySlug = `query BookServerBookBySlug($slug: String!) {
  books(where: {slug: {_eq: $slug}}, limit: 1) { id }
}`

// BookIDsBySlug finds the Hardcover book with this slug (none: empty).
func (c *Client) BookIDsBySlug(ctx context.Context, prio Priority, slug string) ([]int64, error) {
	var out struct {
		Books []struct {
			ID flexInt `json:"id"`
		} `json:"books"`
	}
	if err := c.Do(ctx, prio, "BookServerBookBySlug", qBookBySlug, map[string]any{"slug": slug}, &out); err != nil {
		return nil, err
	}
	var ids []int64
	for _, b := range out.Books {
		if b.ID != 0 {
			ids = append(ids, int64(b.ID))
		}
	}
	return ids, nil
}
