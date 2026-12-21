package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"bookserver/internal/jobs"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
	"golang.org/x/text/unicode/norm"
)

const KindEditionScan = "editionScan"

var seriesSuffix = regexp.MustCompile(`(?i)\s*[(\[][^()\[\]]*\b(book|series|volume|vol|part|band)\b[^()\[\]]*[)\]]\s*$`)

func words(s string) []string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Mn, r), r == '’', r == '‘', r == 39:
			return -1
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			return unicode.ToLower(r)
		default:
			return ' '
		}
	}, norm.NFD.String(s))
	return strings.Fields(s)
}
func editionTitle(s string) string {
	head, _, _ := strings.Cut(s, ":")
	w := words(seriesSuffix.ReplaceAllString(head, ""))
	if len(w) > 1 && (w[0] == "the" || w[0] == "a") {
		w = w[1:]
	}
	return strings.Join(w, " ")
}
func editionAuthor(s string) string {
	w := words(s)
	slices.Sort(w)
	return strings.Join(slices.Compact(w), " ")
}

// Keep both names for books renamed by metadata application.
func indexEditions(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT b.id,b.title,coalesce(a.name,''),coalesce(m.file_values,'{}')
 FROM edition_dirty d JOIN books b ON b.id=d.book_id LEFT JOIN book_authors ba ON ba.book_id=b.id
 LEFT JOIN authors a ON a.id=ba.author_id LEFT JOIN book_metadata m ON m.book_id=b.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type key struct {
		id            int64
		title, author string
	}
	var keys []key
	for rows.Next() {
		var k key
		var file string
		if err := rows.Scan(&k.id, &k.title, &k.author, &file); err != nil {
			return err
		}
		keys = append(keys, k)
		var fv struct {
			Title   string
			Authors []string
		}
		if err := json.Unmarshal([]byte(file), &fv); err != nil {
			return err
		}
		for _, a := range fv.Authors {
			keys = append(keys, key{k.id, fv.Title, a})
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM edition_keys WHERE book_id IN (SELECT book_id FROM edition_dirty)"); err != nil {
		return err
	}
	for _, k := range keys {
		t, a := editionTitle(k.title), editionAuthor(k.author)
		if t != "" && a != "" {
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO edition_keys VALUES(?,?,?)", k.id, t, a); err != nil {
				return err
			}
		}
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM edition_dirty")
	return err
}

func (im *Importer) normalizedMatch(ctx context.Context, title, author string) (int64, string, error) {
	var id int64
	err := im.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
		if err := indexEditions(ctx, tx); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT coalesce(min(book_id),0) FROM edition_keys WHERE title=? AND author=?", editionTitle(title), editionAuthor(author)).Scan(&id)
	})
	if err != nil || id == 0 {
		return 0, "", err
	}
	return id, ReasonSameTitleAuthor, nil
}

func (im *Importer) RegisterEditions(ctx context.Context, jm *jobs.Manager) error {
	jm.Register(KindEditionScan, jobs.Kind{Title: "Other editions", Lane: KindEditionScan, Run: func(ctx context.Context, r *jobs.Run) (any, error) {
		r.Progress(.05, "Comparing titles, authors and Hardcover links")
		n, err := im.scanEditions(ctx)
		if err != nil {
			return nil, err
		}
		r.Progress(1, fmt.Sprintf("%d new review items", n))
		slog.Info("Checked the library for other editions", "code", "IMP-150", "items", n)
		return map[string]int{"items": n}, nil
	}})
	jm.DescribeTask(KindEditionScan, "", jobs.TaskInfo{Title: "Other editions", Description: "Check the library for possible duplicate editions."})
	var started bool
	if err := im.Store.R.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM settings WHERE key='editions.scanned')
 OR EXISTS(SELECT 1 FROM jobs WHERE kind=? AND status IN ('queued','running'))`, KindEditionScan).Scan(&started); err != nil || started {
		return err
	}
	_, err := jm.Enqueue(ctx, KindEditionScan, "Check the library for other editions", struct{}{})
	return err
}

func (im *Importer) scanEditions(ctx context.Context) (int, error) {
	var ids []int64
	err := im.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
		if err := indexEditions(ctx, tx); err != nil {
			return err
		}
		for _, q := range []string{
			`INSERT OR IGNORE INTO edition_pairs(newer,older,reason)
 SELECT a.book_id,b.book_id,'sameHardcoverBook' FROM edition_links a JOIN edition_links b ON a.hc_id=b.hc_id AND b.book_id<a.book_id
 WHERE NOT EXISTS(SELECT 1 FROM edition_skip WHERE book_id=a.book_id)`,
			`INSERT OR IGNORE INTO edition_pairs(newer,older,reason)
 SELECT a.book_id,b.book_id,'sameTitleAuthor' FROM edition_keys a JOIN edition_keys b ON a.title=b.title AND a.author=b.author AND b.book_id<a.book_id
 WHERE NOT EXISTS(SELECT 1 FROM edition_skip WHERE book_id=a.book_id)`,
			`INSERT OR IGNORE INTO settings(key,value,updated_at) VALUES('editions.scanned','true',CURRENT_TIMESTAMP)`,
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		var err error
		ids, err = store.OfferEditions(ctx, tx)
		return err
	})
	if err == nil && im.Review != nil {
		im.Review.Added(ids...)
	}
	return len(ids), err
}
