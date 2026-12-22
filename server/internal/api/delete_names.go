package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"bookserver/internal/search"
	"golang.org/x/text/language"
)

// doomed is one book of the delete preview with the details that could set
// it apart from another of the same name.
type doomed struct {
	DeletePreviewBook
	series    sql.NullString
	index     sql.NullFloat64
	published string
	publisher string
	isbn      string
	language  string
	added     time.Time
}

// doomedBooks names the books with these ids (a JSON array), by title.
func (s *Server) doomedBooks(ctx context.Context, ids string) ([]DeletePreviewBook, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT b.id, b.title,
 (SELECT json_group_array(name) FROM (SELECT a.name FROM book_authors ba JOIN authors a ON a.id=ba.author_id
  WHERE ba.book_id=b.id ORDER BY ba.position)),
 s.name, b.series_index, coalesce(b.published_date,''), coalesce(b.publisher,''), coalesce(b.isbn,''),
 coalesce(b.language,''), b.added_at
 FROM books b LEFT JOIN series s ON s.id=b.series_id
 WHERE b.id IN (SELECT value FROM json_each(?)) ORDER BY b.sort_title, b.id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var books []*doomed
	for rows.Next() {
		b := &doomed{}
		var authors string
		if err := rows.Scan(&b.Id, &b.Title, &authors, &b.series, &b.index, &b.published, &b.publisher,
			&b.isbn, &b.language, &b.added); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(authors), &b.Authors); err != nil {
			return nil, err
		}
		books = append(books, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Books whose lines would read the same: case, accents and punctuation
	// (a curly apostrophe) are too small a difference to tell by.
	alike := map[string][]*doomed{}
	for _, b := range books {
		name := search.Normalize(b.Title) + "\x00" + search.Normalize(strings.Join(b.Authors, " "))
		alike[name] = append(alike[name], b)
	}
	for _, group := range alike {
		if len(group) > 1 {
			distinguish(group)
		}
	}
	out := make([]DeletePreviewBook, len(books))
	for i, b := range books {
		out[i] = b.DeletePreviewBook
	}
	return out, nil
}

// The details that can tell two books apart, the most telling first. value is
// what would be read on screen ("" = the book has none).
var distinctions = []struct {
	value func(*doomed) string
	set   func(*BookDistinction, *doomed)
}{
	{func(b *doomed) string {
		if !b.series.Valid {
			return ""
		}
		v := strings.ToLower(b.series.String)
		if b.index.Valid {
			v += " " + strconv.FormatFloat(b.index.Float64, 'f', -1, 64)
		}
		return v
	}, func(d *BookDistinction, b *doomed) {
		d.Series = &BookSeriesPlace{Name: b.series.String}
		if b.index.Valid {
			d.Series.Index = &b.index.Float64
		}
	}},
	{func(b *doomed) string { return year(b.published) },
		func(d *BookDistinction, b *doomed) { v := year(b.published); d.Year = &v }},
	{func(b *doomed) string { return strings.ToLower(b.publisher) },
		func(d *BookDistinction, b *doomed) { d.Publisher = &b.publisher }},
	{func(b *doomed) string { return b.isbn },
		func(d *BookDistinction, b *doomed) { d.Isbn = &b.isbn }},
	{func(b *doomed) string {
		if b.language == "" {
			return ""
		}
		// "eng" and "en" are both shown as English.
		return language.Make(b.language).String()
	}, func(d *BookDistinction, b *doomed) { d.Language = &b.language }},
	// Shown to the minute.
	{func(b *doomed) string { return b.added.Truncate(time.Minute).UTC().Format(time.RFC3339) },
		func(d *BookDistinction, b *doomed) { d.AddedAt = &b.added }},
}

func year(published string) string {
	if len(published) < 4 {
		return ""
	}
	return published[:4]
}

// distinguish gives same-named books just enough details that no two show the
// same ones. A detail is taken only when it is not the same for all of them
// and either separates two more books or gives one that shows nothing yet
// something to show; books that nothing separates are numbered.
func distinguish(group []*doomed) {
	shown := make([]string, len(group))
	blank := make([]bool, len(group))
	for i, b := range group {
		b.Distinguish = &BookDistinction{}
		blank[i] = true
	}
	different := func(s []string) int { return len(slices.Compact(slices.Sorted(slices.Values(s)))) }
	for _, d := range distinctions {
		values := make([]string, len(group))
		next := slices.Clone(shown)
		fills := false
		for i, b := range group {
			values[i] = d.value(b)
			next[i] += "\x00" + values[i]
			fills = fills || (blank[i] && values[i] != "")
		}
		if different(values) == 1 || (!fills && different(next) == different(shown)) {
			continue
		}
		shown = next
		for i, b := range group {
			if values[i] != "" {
				d.set(b.Distinguish, b)
				blank[i] = false
			}
		}
	}
	tied := map[string][]*doomed{}
	for i, b := range group {
		tied[shown[i]] = append(tied[shown[i]], b)
	}
	for _, same := range tied {
		if len(same) < 2 {
			continue
		}
		slices.SortFunc(same, func(a, b *doomed) int { return int(a.Id - b.Id) })
		for i, b := range same {
			n := i + 1
			b.Distinguish.Copy = &n
		}
	}
}
