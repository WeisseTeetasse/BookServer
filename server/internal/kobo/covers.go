package kobo

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bookserver/internal/store"
)

// Large covers.
//
// A Kobo fetches a book's large cover when the book is new to it and when it
// downloads the book, and keeps it under the cover's id (CoverImageId). If
// that fails (Wi-Fi off, say) it does not ask again: it then loads the small
// cover anew on every page that shows the book (seen on a Libra 2,
// 2026-12-19). A new id makes a cover new to it, so:
//
//   - the id carries the cover's version: a changed cover is fetched;
//   - the server notes which large covers each Kobo fetched, and offers one
//     that is missing again, as a changed book with the next id.

// coverRetry is how long a Kobo gets to fetch a large cover before it is
// offered again, per attempt. The first wait (5 minutes: owner, 2026-12-19) is
// for fetches still under way. After the last one the server gives up.
var coverRetry = []time.Duration{5 * time.Minute, 2 * time.Hour, 12 * time.Hour, 24 * time.Hour, 72 * time.Hour}

// largeCover is the height from which a Kobo asks for the cover it keeps;
// smaller ones are served from the thumbnail.
const largeCover = 540

// imageID is a cover's id on a Kobo: "<book uuid>-<version>", with
// "-<attempt>" when it was offered again. A book without a cover has the uuid.
func imageID(b *store.BookMeta, attempt int64) string {
	if b.CoverVersion == 0 {
		return b.UUID
	}
	id := b.UUID + "-" + strconv.FormatInt(b.CoverVersion, 10)
	if attempt > 0 {
		id += "-" + strconv.FormatInt(attempt, 10)
	}
	return id
}

// parseImageID splits an image id. version is 0 for a bare uuid: what Kobos
// got before covers had versions, and the ids of store books.
func parseImageID(id string) (bookUUID string, version, attempt int64) {
	const uuidLen = 36
	if len(id) <= uuidLen || id[uuidLen] != '-' {
		return id, 0, 0
	}
	v, a, again := strings.Cut(id[uuidLen+1:], "-")
	version, err := strconv.ParseInt(v, 10, 64)
	if err != nil || version < 1 {
		return id, 0, 0
	}
	if again {
		if attempt, err = strconv.ParseInt(a, 10, 64); err != nil || attempt < 1 {
			return id, 0, 0
		}
	}
	return id[:uuidLen], version, attempt
}

// deviceCover is the large cover a device was offered for a book.
type deviceCover struct {
	Version, Attempt int64
	Fetched          bool
	OfferedAt        time.Time
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// deviceCovers lists the covers offered to a device, by book uuid; of one
// book when bookUUID is set.
func deviceCovers(ctx context.Context, q querier, deviceID int64, bookUUID string) (map[string]deviceCover, error) {
	rows, err := q.QueryContext(ctx, `SELECT book_uuid, cover_version, attempt, fetched, offered_at FROM kobo_device_covers
		WHERE device_id = ?1 AND (?2 = '' OR book_uuid = ?2)`, deviceID, bookUUID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]deviceCover{}
	for rows.Next() {
		var u string
		var c deviceCover
		if err := rows.Scan(&u, &c.Version, &c.Attempt, &c.Fetched, &c.OfferedAt); err != nil {
			return nil, err
		}
		out[u] = c
	}
	return out, rows.Err()
}

// id is the image id the device has (or gets) for the book's present cover.
func (c deviceCover) id(b *store.BookMeta) string {
	if c.Version != b.CoverVersion {
		return imageID(b, 0)
	}
	return imageID(b, c.Attempt)
}

// due: the device was offered the book's present cover, had time to fetch it
// and did not.
func (c deviceCover) due(b *store.BookMeta, now time.Time) bool {
	return b.CoverVersion > 0 && c.Version == b.CoverVersion && !c.Fetched &&
		c.Attempt < int64(len(coverRetry)) && now.Sub(c.OfferedAt) >= coverRetry[c.Attempt]
}

// offerCover records that this answer offers the book's present cover. One
// offered before keeps its id and state; again gives it the next id.
func offerCover(ctx context.Context, tx *sql.Tx, deviceID int64, b *store.BookMeta, again bool, now time.Time) error {
	if b.CoverVersion == 0 {
		return nil
	}
	q := `INSERT INTO kobo_device_covers (device_id, book_uuid, cover_version, offered_at) VALUES (?1, ?2, ?3, ?4)
		ON CONFLICT (device_id, book_uuid) DO UPDATE SET cover_version = excluded.cover_version, attempt = 0, fetched = 0, offered_at = excluded.offered_at
		WHERE cover_version != excluded.cover_version`
	if again {
		q = `UPDATE kobo_device_covers SET attempt = attempt + 1, offered_at = ?4 WHERE device_id = ?1 AND book_uuid = ?2 AND cover_version = ?3`
	}
	_, err := tx.ExecContext(ctx, q, deviceID, b.UUID, b.CoverVersion, now)
	return err
}

// coverFetched notes that a device got a book's large cover under an id. Only
// the id it was offered last counts: it keeps the cover under that one.
func (s *Service) coverFetched(ctx context.Context, deviceID int64, b *store.BookMeta, version, attempt int64) {
	q := `INSERT INTO kobo_device_covers (device_id, book_uuid, cover_version, attempt, fetched, offered_at) VALUES (?1, ?2, ?3, ?4, 1, ?5)
		ON CONFLICT (device_id, book_uuid) DO UPDATE SET fetched = 1
		WHERE fetched = 0 AND cover_version = excluded.cover_version AND attempt = excluded.attempt`
	switch version {
	case b.CoverVersion:
	case 0: // a bare uuid, from before covers had versions
		q = `INSERT INTO kobo_device_covers (device_id, book_uuid, cover_version, attempt, fetched, offered_at) VALUES (?1, ?2, ?3, ?4, 1, ?5)
			ON CONFLICT (device_id, book_uuid) DO NOTHING`
	default:
		return // the id of an older cover
	}
	if _, err := s.Store.W.ExecContext(ctx, q, deviceID, b.UUID, b.CoverVersion, attempt, time.Now().UTC()); err != nil {
		slog.Warn("Could not note that a Kobo fetched a cover; it may be offered again", "code", "KOB-241", "device", deviceID, "book", b.ID, "err", err)
	}
}

// sentWriter counts what a response really sent.
type sentWriter struct {
	http.ResponseWriter
	status int
	n      int64
	err    error
}

func (w *sentWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *sentWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.n += int64(n)
	if err != nil {
		w.err = err
	}
	return n, err
}

// whole: the full answer went out (or the Kobo has it already). Bytes still
// in the network when the Kobo drops off count as sent.
func (w *sentWriter) whole() bool {
	return w.err == nil && (w.status == http.StatusNotModified ||
		w.status == http.StatusOK && w.Header().Get("Content-Length") == strconv.FormatInt(w.n, 10))
}
