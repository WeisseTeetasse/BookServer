package content

import (
	"strings"

	"bookserver/internal/search"
)

// Query is typed text read as a search inside books: words (all on the
// same page, the last one as a prefix) and "quoted phrases".
type Query struct {
	Phrases [][]string // each a sequence of normalized words; a lone word is a phrase of one
	Prefix  bool       // the last phrase's last word matches as a prefix
}

// ParseQuery reads typed text. An empty Query has no phrases.
func ParseQuery(q string) Query {
	var out Query
	rest := q
	for {
		i := strings.IndexByte(rest, '"')
		if i < 0 {
			break
		}
		for _, w := range strings.Fields(search.Normalize(rest[:i])) {
			out.Phrases = append(out.Phrases, []string{w})
		}
		rest = rest[i+1:]
		j := strings.IndexByte(rest, '"')
		var ph string
		if j < 0 {
			ph, rest = rest, ""
		} else {
			ph, rest = rest[:j], rest[j+1:]
		}
		if ws := strings.Fields(search.Normalize(ph)); len(ws) > 0 {
			out.Phrases = append(out.Phrases, ws)
		}
	}
	words := strings.Fields(search.Normalize(rest))
	for _, w := range words {
		out.Phrases = append(out.Phrases, []string{w})
	}
	// Prefix only for a trailing bare word being typed.
	out.Prefix = len(words) > 0 && !strings.HasSuffix(q, " ")
	return out
}

// Expr is the FTS5 match expression.
func (q Query) Expr() string {
	parts := make([]string, len(q.Phrases))
	for i, ph := range q.Phrases {
		parts[i] = `"` + strings.ReplaceAll(strings.Join(ph, " "), `"`, `""`) + `"`
		if q.Prefix && i == len(q.Phrases)-1 && len(ph) == 1 {
			parts[i] += "*"
		}
	}
	return strings.Join(parts, " ")
}

// MatchExpr is ParseQuery(q).Expr().
func MatchExpr(q string) string { return ParseQuery(q).Expr() }
