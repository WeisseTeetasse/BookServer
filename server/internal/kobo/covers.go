package kobo

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"bookserver/internal/store"
)

// Large covers.
//
// A Kobo keeps cover files under the cover's id (CoverImageId) and shows only
// those when it is offline. It fetches them when the book is new to it, when
// it downloads the book, and on a ChangedEntitlement for a book whose id has
// no files yet. A new id in ChangedProductMetadata alone is not enough: the
// Kobo then loads the picture anew on every page and has none offline (files
// of a Libra 2, 2026-12-24). It never asks again by itself. So:
//
//   - the id carries the cover's version: a changed cover gets a new one;
//   - the id stays as long as the picture does, whatever else changes;
//   - the server notes which large covers each Kobo fetched, and asks it to
//     fetch a missing one with a ChangedEntitlement under the id it has.

// coverWait is how long a Kobo gets to fetch a large cover before it is asked
// again, by the number of requests so far. A changed cover starts at 0 (asked
// for as soon as the Kobo has the id), a new book at 1: it fetches its cover
// by itself (5 minutes: owner, 2026-12-19). After the last one the server
// gives up.
var coverWait = []time.Duration{0, 5 * time.Minute, 2 * time.Hour, 12 * time.Hour, 24 * time.Hour, 72 * time.Hour}

// keyCoverTrial limits these requests to some books (uuids, separated by
// commas) while they are being tried on a real Kobo. Not set: every book.
const keyCoverTrial = "kobo.coverTrial"

// largeCover is the height from which a Kobo asks for the cover it keeps;
// smaller ones are served from the thumbnail.
const largeCover = 540

// maxCoverBytes is the largest picture a Kobo takes. One over 2 MiB is not
// saved, and the sync hangs on it for about two minutes (Libra 2, 2026-12-24:
// 2.0 MB was saved, 2.1 to 4.0 MB were not).
const maxCoverBytes = 2_000_000

// imageID is the id a Kobo gets for the book's present cover:
// "<book uuid>-<version>", or the uuid for a book without a cover.
func imageID(b *store.BookMeta) string {
	if b.CoverVersion == 0 {
		return b.UUID
	}
	return b.UUID + "-" + strconv.FormatInt(b.CoverVersion, 10)
}

// parseImageID splits an image id. version is 0 for a bare uuid: what Kobos
// got before covers had versions, and the ids of store books. attempt is the
// third part that ids had until 2026-12-24.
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
	ImageID          string // "" = not known (no row)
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
	rows, err := q.QueryContext(ctx, `SELECT book_uuid, image_id, cover_version, attempt, fetched, offered_at FROM kobo_device_covers
		WHERE device_id = ?1 AND (?2 = '' OR book_uuid = ?2)`, deviceID, bookUUID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]deviceCover{}
	for rows.Next() {
		var u string
		var c deviceCover
		if err := rows.Scan(&u, &c.ImageID, &c.Version, &c.Attempt, &c.Fetched, &c.OfferedAt); err != nil {
			return nil, err
		}
		out[u] = c
	}
	return out, rows.Err()
}

// current: the device was offered the book's present cover.
func (c deviceCover) current(b *store.BookMeta) bool {
	return c.ImageID != "" && c.Version == b.CoverVersion
}

// id is the image id the device has (or gets) for the book's present cover.
func (c deviceCover) id(b *store.BookMeta) string {
	if c.current(b) {
		return c.ImageID
	}
	return imageID(b)
}

// due: the device was offered the book's present cover, had time to fetch it
// and did not.
func (c deviceCover) due(b *store.BookMeta, now time.Time) bool {
	return b.CoverVersion > 0 && c.current(b) && !c.Fetched &&
		c.Attempt < int64(len(coverWait)) && now.Sub(c.OfferedAt) >= coverWait[c.Attempt]
}

// offerCover records that this answer offers the book's present cover to a
// device that was not offered it before.
func offerCover(ctx context.Context, tx *sql.Tx, deviceID int64, b *store.BookMeta, newBook bool, now time.Time) error {
	if b.CoverVersion == 0 {
		return nil
	}
	attempt := 0
	if newBook {
		attempt = 1
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO kobo_device_covers (device_id, book_uuid, image_id, cover_version, attempt, offered_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (device_id, book_uuid) DO UPDATE SET image_id = excluded.image_id, cover_version = excluded.cover_version,
			attempt = excluded.attempt, fetched = 0, offered_at = excluded.offered_at`,
		deviceID, b.UUID, imageID(b), b.CoverVersion, attempt, now)
	return err
}

// askCover records that this answer asks the device to fetch the cover.
func askCover(ctx context.Context, tx *sql.Tx, deviceID int64, bookUUID string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE kobo_device_covers SET attempt = attempt + 1, offered_at = ? WHERE device_id = ? AND book_uuid = ?`,
		now, deviceID, bookUUID)
	return err
}

// oldCover records the cover of a book that was sent before covers were
// tracked and has not changed since: the device has it under the bare uuid.
// Whether it fetched it is not known; it is taken as fetched.
func oldCover(ctx context.Context, tx *sql.Tx, deviceID int64, b *store.BookMeta, now time.Time) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO kobo_device_covers (device_id, book_uuid, image_id, cover_version, fetched, offered_at)
		VALUES (?1, ?2, ?2, ?3, 1, ?4)`, deviceID, b.UUID, b.CoverVersion, now)
	return err
}

// coverTrial tells for which books covers may be asked for (keyCoverTrial).
func (s *Service) coverTrial(ctx context.Context) (func(bookUUID string) bool, error) {
	v, err := s.setting(ctx, keyCoverTrial)
	if err != nil || v == "" {
		return func(string) bool { return true }, err
	}
	some := strings.Split(v, ",")
	return func(u string) bool { return slices.Contains(some, u) }, nil
}

// coverFetched notes that a device got a book's large cover under an id. Only
// the id it was offered last counts: it keeps the cover under that one.
func (s *Service) coverFetched(ctx context.Context, deviceID int64, b *store.BookMeta, id string) {
	_, version, _ := parseImageID(id)
	q := `UPDATE kobo_device_covers SET fetched = 1 WHERE device_id = ?1 AND book_uuid = ?2 AND image_id = ?3 AND fetched = 0`
	args := []any{deviceID, b.UUID, id}
	if version == 0 || version == b.CoverVersion {
		q = `INSERT INTO kobo_device_covers (device_id, book_uuid, image_id, cover_version, fetched, offered_at) VALUES (?1, ?2, ?3, ?4, 1, ?5)
			ON CONFLICT (device_id, book_uuid) DO UPDATE SET fetched = 1 WHERE fetched = 0 AND image_id = excluded.image_id`
		args = append(args, b.CoverVersion, time.Now().UTC())
	}
	if _, err := s.Store.W.ExecContext(ctx, q, args...); err != nil {
		slog.Warn("Could not note that a Kobo fetched a cover; it may be asked to fetch it again", "code", "KOB-241", "device", deviceID, "book", b.ID, "err", err)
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
