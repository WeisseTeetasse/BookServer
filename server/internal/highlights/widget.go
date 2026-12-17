package highlights

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"time"
)

// What the home "Highlights" widget shows (feat/highlights-widget). One
// widget with four modes, all worked out here so any UI only draws them:
//
//   - quote:   one highlight for the day. Every highlight gets a key from a
//     hash of the local date and its id; starred ones weigh StarWeight times
//     as much. The lowest key wins, so the pick stays the same all day and a
//     new highlight only changes it if it happens to win. shuffle=true picks
//     a random one instead (not the excluded one), for "show another".
//   - latest:  the newest highlights.
//   - reading: the newest highlights from books with status reading.
//   - stats:   counts for this year and all time, and the book highlighted
//     most this year.
//
// Highlights and notes count; bookmarks and deleted ones never do.

// StarWeight is how much more often a starred highlight is the day's quote.
const StarWeight = 4

// Quotes longer than this are left out of the day's pick while shorter ones
// exist (a whole page does not read as a quote).
const quoteMaxLen = 600

// WidgetQuery selects what the widget shows.
type WidgetQuery struct {
	Mode    string // quote (default) | latest | reading | stats
	Limit   int    // latest, reading: how many (default 5)
	Shuffle bool   // quote: a random pick instead of the day's
	Exclude int64  // quote with shuffle: not this one
}

// TopBook is the book highlighted most in a year.
type TopBook struct {
	BookID       int64    `json:"bookId"`
	Title        string   `json:"title"`
	Authors      []string `json:"authors"`
	CoverVersion int64    `json:"coverVersion"`
	CoverColor   string   `json:"coverColor,omitempty"`
	Count        int      `json:"count"`
}

// WidgetStats are the figures of the stats mode.
type WidgetStats struct {
	Year          int      `json:"year"`
	ThisYear      int      `json:"thisYear"`
	AllTime       int      `json:"allTime"`
	Starred       int      `json:"starred"`
	BooksThisYear int      `json:"booksThisYear"`
	TopBook       *TopBook `json:"topBook"`
}

// Widget is the answer for one mode.
type Widget struct {
	Mode  string       `json:"mode"`
	Day   string       `json:"day"` // local date the quote belongs to
	Items []Highlight  `json:"items"`
	Pool  int          `json:"pool"` // how many highlights the mode chooses from
	Stats *WidgetStats `json:"stats"`
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().In(s.loc())
	}
	return time.Now().In(s.loc())
}

func (s *Service) loc() *time.Location {
	if s.Loc != nil {
		return s.Loc
	}
	return time.Local
}

// live is the condition for highlights the widget may show.
const live = "a.deleted_at IS NULL AND a.kind IN ('highlight', 'note') AND a.text != ''"

func (s *Service) Widget(ctx context.Context, q WidgetQuery) (Widget, error) {
	now := s.now()
	out := Widget{Mode: q.Mode, Day: now.Format(time.DateOnly), Items: []Highlight{}}
	limit := q.Limit
	if limit <= 0 {
		limit = 5
	}
	limit = min(limit, 20)
	switch q.Mode {
	case "latest":
		return out, s.widgetList(ctx, &out, "", limit)
	case "reading":
		return out, s.widgetList(ctx, &out,
			" AND a.book_id IN (SELECT book_id FROM reading_states WHERE status = 'reading')", limit)
	case "stats":
		st, err := s.widgetStats(ctx, now)
		out.Stats = &st
		out.Pool = st.AllTime
		return out, err
	default:
		out.Mode = "quote"
		return out, s.widgetQuote(ctx, &out, q, now)
	}
}

func (s *Service) widgetList(ctx context.Context, out *Widget, and string, limit int) error {
	w := " WHERE " + live + and
	if err := s.Store.R.QueryRowContext(ctx, "SELECT COUNT(*)"+from+w).Scan(&out.Pool); err != nil {
		return err
	}
	rows, err := s.Store.R.QueryContext(ctx, "SELECT "+cols+from+w+" ORDER BY a.created_at DESC, a.id DESC LIMIT ?", limit)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		h, err := scan(rows)
		if err != nil {
			return err
		}
		out.Items = append(out.Items, h)
	}
	return rows.Err()
}

type candidate struct {
	id      int64
	starred bool
	short   bool
}

func (s *Service) widgetQuote(ctx context.Context, out *Widget, q WidgetQuery, now time.Time) error {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT a.id, a.starred, length(a.text) <= ?`+from+` WHERE `+live+` ORDER BY a.id`, quoteMaxLen)
	if err != nil {
		return err
	}
	var all []candidate
	shorts := 0
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.starred, &c.short); err != nil {
			rows.Close()
			return err
		}
		if c.short {
			shorts++
		}
		all = append(all, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	out.Pool = len(all)
	pool := all
	if shorts > 0 && shorts < len(all) {
		pool = pool[:0:0]
		for _, c := range all {
			if c.short {
				pool = append(pool, c)
			}
		}
	}
	if q.Shuffle && q.Exclude > 0 && len(pool) > 1 {
		kept := pool[:0:0]
		for _, c := range pool {
			if c.id != q.Exclude {
				kept = append(kept, c)
			}
		}
		pool = kept
	}
	if len(pool) == 0 {
		return nil
	}
	var day string
	if !q.Shuffle {
		day = out.Day
	}
	id := pickWeighted(pool, day)
	h, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	out.Items = append(out.Items, h)
	return nil
}

// pickWeighted chooses one candidate, starred ones StarWeight times as
// likely: each gets the key -ln(u)/weight and the lowest key wins. With a
// day, u comes from a hash of the day and the id (the same all day);
// without one, from a random source.
func pickWeighted(pool []candidate, day string) int64 {
	best, bestKey := pool[0].id, math.Inf(1)
	for _, c := range pool {
		var u float64
		if day != "" {
			h := fnv.New64a()
			h.Write([]byte(day))
			var b [8]byte
			binary.LittleEndian.PutUint64(b[:], uint64(c.id))
			h.Write(b[:])
			u = (float64(mix64(h.Sum64())>>11) + 0.5) / (1 << 53)
		} else {
			u = 1 - rand.Float64() // (0, 1]
		}
		w := 1.0
		if c.starred {
			w = StarWeight
		}
		if k := -math.Log(u) / w; k < bestKey {
			best, bestKey = c.id, k
		}
	}
	return best
}

func (s *Service) widgetStats(ctx context.Context, now time.Time) (WidgetStats, error) {
	st := WidgetStats{Year: now.Year()}
	start := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, now.Location()).UTC()
	end := time.Date(now.Year()+1, 1, 1, 0, 0, 0, 0, now.Location()).UTC()
	err := s.Store.R.QueryRowContext(ctx, `SELECT
		COUNT(*),
		COUNT(*) FILTER (WHERE a.created_at >= ? AND a.created_at < ?),
		COUNT(*) FILTER (WHERE a.starred = 1),
		COUNT(DISTINCT a.book_id) FILTER (WHERE a.created_at >= ? AND a.created_at < ?)`+from+` WHERE `+live,
		start, end, start, end).Scan(&st.AllTime, &st.ThisYear, &st.Starred, &st.BooksThisYear)
	if err != nil {
		return st, err
	}
	var top TopBook
	var authors string
	err = s.Store.R.QueryRowContext(ctx, `SELECT a.book_id, b.title, b.cover_version, COALESCE(b.cover_color, ''), COUNT(*) AS n,
		COALESCE((SELECT json_group_array(name) FROM (SELECT au.name FROM book_authors ba JOIN authors au ON au.id = ba.author_id
			WHERE ba.book_id = a.book_id ORDER BY ba.position)), '[]')`+from+` WHERE `+live+` AND a.created_at >= ? AND a.created_at < ?
		GROUP BY a.book_id ORDER BY n DESC, MAX(a.created_at) DESC LIMIT 1`, start, end).
		Scan(&top.BookID, &top.Title, &top.CoverVersion, &top.CoverColor, &top.Count, &authors)
	if err == nil {
		_ = json.Unmarshal([]byte(authors), &top.Authors)
		if top.Authors == nil {
			top.Authors = []string{}
		}
		st.TopBook = &top
		return st, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	return st, err
}

// mix64 is the splitmix64 finaliser: FNV alone spreads ids that differ in
// one byte too little for an even pick.
func mix64(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return x
}
