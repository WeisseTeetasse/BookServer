package kobo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"bookserver/internal/store"
)

// syncBatch is how many books one sync response carries; the Kobo asks
// again while the response says "continue".
const syncBatch = 100

// What each sync remembers lives in the database per device, so the sync
// token only carries the Kobo store's own token (to pass on to the store).

const tokenPrefix = "BS1."

type syncToken struct {
	Store string `json:"store,omitempty"` // the Kobo store's sync token
}

func parseToken(h string) syncToken {
	var t syncToken
	if strings.HasPrefix(h, tokenPrefix) {
		if data, err := base64.RawURLEncoding.DecodeString(h[len(tokenPrefix):]); err == nil {
			_ = json.Unmarshal(data, &t)
		}
	}
	return t
}

func (t syncToken) String() string {
	data, _ := json.Marshal(t)
	return tokenPrefix + base64.RawURLEncoding.EncodeToString(data)
}

type deviceBook struct {
	Version    string
	Archived   bool
	KoboStatus string
}

// librarySync works out what the device needs: new and changed books,
// books to remove, "Finished" states and collections. It records them as
// sent. more=true when there is more than one batch.
func (s *Service) librarySync(ctx context.Context, dev Device, base string) (entries []obj, more bool, err error) {
	lock := s.deviceLock(dev.ID)
	lock.Lock()
	defer lock.Unlock()

	// Every book goes to every Kobo (owner's rule: no per-device choice).
	ids, err := s.Store.BookIDs(ctx)
	if err != nil {
		return nil, false, err
	}
	books, err := s.Store.LoadBookMeta(ctx, ids)
	if err != nil {
		return nil, false, err
	}
	sent, err := s.deviceBooks(ctx, dev.ID)
	if err != nil {
		return nil, false, err
	}
	readings, err := s.koboReadings(ctx)
	if err != nil {
		return nil, false, err
	}

	now := time.Now().UTC()
	tx, err := s.Store.W.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	put := func(bookUUID, version string, archived bool, status string) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO kobo_device_books (device_id, book_uuid, version, archived, kobo_status, synced_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (device_id, book_uuid) DO UPDATE SET version = excluded.version, archived = excluded.archived,
				kobo_status = excluded.kobo_status, synced_at = excluded.synced_at`,
			dev.ID, bookUUID, version, archived, sql.NullString{String: status, Valid: status != ""}, now)
		return err
	}

	n := 0
	full := func() bool {
		if n >= syncBatch {
			more = true
			return true
		}
		return false
	}

	// Books no longer in the library (or no longer on the device's shelves).
	wanted := map[string]bool{}
	for _, b := range books {
		wanted[b.UUID] = true
	}
	for u, db := range sent {
		if wanted[u] || full() {
			continue
		}
		if !db.Archived {
			entries = append(entries, obj{"ChangedEntitlement": obj{"BookEntitlement": removedEntitlement(u)}})
			n++
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM kobo_device_books WHERE device_id = ? AND book_uuid = ?", dev.ID, u); err != nil {
			return nil, false, err
		}
	}

	// New and changed books.
	for _, b := range books {
		if full() {
			break
		}
		if _, _, ok := servedFile(b); !ok {
			continue // KEPUB not made yet; it comes with a later sync
		}
		v := bookVersion(b)
		db, known := sent[b.UUID]
		switch {
		case !known:
			r := seedReading(b, readings[b.ID])
			entries = append(entries, obj{"NewEntitlement": obj{
				"BookEntitlement": entitlement(b, false),
				"BookMetadata":    metadata(b, base),
				"ReadingState":    readingStateJSON(b, r),
			}})
			if err := put(b.UUID, v, false, r.Status); err != nil {
				return nil, false, err
			}
			n++
		case db.Archived:
			// Removed on the device: stays off it.
		case db.Version != v:
			entries = append(entries, obj{"ChangedEntitlement": obj{
				"BookEntitlement": entitlement(b, false),
				"BookMetadata":    metadata(b, base),
			}})
			if err := put(b.UUID, v, false, db.KoboStatus); err != nil {
				return nil, false, err
			}
			n++
		}
	}

	if !more {
		// Books read elsewhere (e.g. on Hardcover) become Finished.
		for _, b := range books {
			db, known := sent[b.UUID]
			if !known || db.Archived || b.Reading.Status != "read" || db.KoboStatus == "Finished" {
				continue
			}
			r := koboReading{Status: "Finished", ProgressPercent: ptr(100.0), TimesStarted: 1, LastModified: now}
			if kr, ok := readings[b.ID]; ok {
				r.TimesStarted = max(kr.TimesStarted, 1)
				r.Location = kr.Location
			}
			entries = append(entries, obj{"ChangedReadingState": obj{"ReadingState": readingStateJSON(b, r)}})
			if _, err := tx.ExecContext(ctx, "UPDATE kobo_device_books SET kobo_status = 'Finished' WHERE device_id = ? AND book_uuid = ?",
				dev.ID, b.UUID); err != nil {
				return nil, false, err
			}
		}

		tags, err := s.tagEntries(ctx, tx, dev)
		if err != nil {
			return nil, false, err
		}
		entries = append(entries, tags...)
	}

	if _, err := tx.ExecContext(ctx, "UPDATE kobo_devices SET last_sync_at = ? WHERE id = ?", now, dev.ID); err != nil {
		return nil, false, err
	}
	return entries, more, tx.Commit()
}

func ptr[T any](v T) *T { return &v }

// seedReading is the state a book starts with on a device: what a Kobo last
// reported (exact position), else the library's status and progress. A Kobo
// position behind the progress taken over from Hardcover counts as none, and so
// does the time left from there; the time spent is real and stays.
func seedReading(b *store.BookMeta, kr *koboReading) koboReading {
	status := statusFor(b.Reading.Status)
	if koboBehindSeed(kr) && b.Reading.Progress.Valid {
		r := *kr
		r.Status = status
		r.TimesStarted = max(r.TimesStarted, 1)
		r.Location = nil
		r.RemainMinutes = nil
		r.ProgressPercent = ptr(b.Reading.Progress.Float64 * 100)
		r.ContentPercent = r.ProgressPercent
		return r
	}
	if kr != nil && kr.Status == status {
		return *kr
	}
	r := koboReading{Status: status, LastModified: time.Now().UTC()}
	if b.Reading.UpdatedAt.Valid {
		r.LastModified = b.Reading.UpdatedAt.Time
	}
	if kr != nil {
		r.TimesStarted = kr.TimesStarted
		if status == "Reading" {
			r.Location, r.ProgressPercent, r.ContentPercent = kr.Location, kr.ProgressPercent, kr.ContentPercent
		}
	}
	if status != "ReadyToRead" && r.TimesStarted == 0 {
		r.TimesStarted = 1
	}
	if r.ProgressPercent == nil {
		switch {
		case status == "Finished":
			r.ProgressPercent = ptr(100.0)
		case b.Reading.Progress.Valid:
			// Both percentages, as Calibre-Web sends them: with no exact
			// position the Kobo opens the book near this spot (e.g. progress
			// taken over from Hardcover once).
			r.ProgressPercent = ptr(b.Reading.Progress.Float64 * 100)
			if r.ContentPercent == nil {
				r.ContentPercent = r.ProgressPercent
			}
		}
	}
	return r
}

func (s *Service) deviceBooks(ctx context.Context, deviceID int64) (map[string]deviceBook, error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT book_uuid, version, archived, COALESCE(kobo_status, '')
		FROM kobo_device_books WHERE device_id = ?`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]deviceBook{}
	for rows.Next() {
		var u string
		var db deviceBook
		if err := rows.Scan(&u, &db.Version, &db.Archived, &db.KoboStatus); err != nil {
			return nil, err
		}
		out[u] = db
	}
	return out, rows.Err()
}

// booksOnDevice lists the books the device has, this sync's included: sent to
// it and not removed on it. A book whose KEPUB is still being made is not one.
func booksOnDevice(ctx context.Context, tx *sql.Tx, deviceID int64) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, "SELECT book_uuid FROM kobo_device_books WHERE device_id = ? AND archived = 0", deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out[u] = true
	}
	return out, rows.Err()
}

// tagEntries sends the device's collections: every shelf, with the shelf's
// books that are on the device (a smart shelf: the books matching it now).
// Call it once this sync's books are recorded: a book that arrives or goes
// changes its collections' lists, so they are sent again.
func (s *Service) tagEntries(ctx context.Context, tx *sql.Tx, dev Device) ([]obj, error) {
	onDevice, err := booksOnDevice(ctx, tx, dev.ID)
	if err != nil {
		return nil, err
	}
	type shelf struct {
		id                int64
		name, kind        string
		created, modified time.Time
		books             []string
	}
	var shelves []*shelf
	byID := map[int64]*shelf{}
	rows, err := tx.QueryContext(ctx, "SELECT id, name, kind, created_at, updated_at FROM shelves ORDER BY position, id")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		sh := &shelf{}
		if err := rows.Scan(&sh.id, &sh.name, &sh.kind, &sh.created, &sh.modified); err != nil {
			rows.Close()
			return nil, err
		}
		shelves = append(shelves, sh)
		byID[sh.id] = sh
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT sb.shelf_id, b.uuid FROM shelf_books sb JOIN books b ON b.id = sb.book_id
		ORDER BY sb.shelf_id, sb.position, sb.added_at`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var u string
		if err := rows.Scan(&id, &u); err != nil {
			rows.Close()
			return nil, err
		}
		if sh := byID[id]; sh != nil && sh.kind == "manual" && onDevice[u] {
			sh.books = append(sh.books, u)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Smart shelves: their current matches.
	var uuids map[int64]string
	for _, sh := range shelves {
		if sh.kind != "smart" {
			continue
		}
		if uuids == nil {
			if uuids, err = bookUUIDs(ctx, tx); err != nil {
				return nil, err
			}
		}
		ids, err := s.Store.ShelfBookIDs(ctx, sh.id)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if u := uuids[id]; onDevice[u] {
				sh.books = append(sh.books, u)
			}
		}
	}

	sentTags := map[string]string{}
	trows, err := tx.QueryContext(ctx, "SELECT tag_id, version FROM kobo_device_tags WHERE device_id = ?", dev.ID)
	if err != nil {
		return nil, err
	}
	for trows.Next() {
		var id, v string
		if err := trows.Scan(&id, &v); err != nil {
			trows.Close()
			return nil, err
		}
		sentTags[id] = v
	}
	trows.Close()

	var out []obj
	now := time.Now().UTC()
	seen := map[string]bool{}
	for _, sh := range shelves {
		id := tagID(sh.id)
		seen[id] = true
		data, _ := json.Marshal([]any{sh.name, sh.books})
		h := sha256.Sum256(data)
		v := hex.EncodeToString(h[:12])
		prev, known := sentTags[id]
		if known && prev == v {
			continue
		}
		key := "NewTag"
		if known {
			key = "ChangedTag"
		}
		out = append(out, obj{key: tagJSON(id, sh.name, sh.created, now, sh.books)})
		if _, err := tx.ExecContext(ctx, `INSERT INTO kobo_device_tags (device_id, tag_id, version) VALUES (?, ?, ?)
			ON CONFLICT (device_id, tag_id) DO UPDATE SET version = excluded.version`, dev.ID, id, v); err != nil {
			return nil, err
		}
	}
	for id := range sentTags {
		if seen[id] {
			continue
		}
		out = append(out, obj{"DeletedTag": obj{"Tag": obj{"Id": id, "LastModified": ts(now)}}})
		if _, err := tx.ExecContext(ctx, "DELETE FROM kobo_device_tags WHERE device_id = ? AND tag_id = ?", dev.ID, id); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// isOurTag reports whether a Kobo tag id belongs to one of our shelves.
func (s *Service) isOurTag(ctx context.Context, deviceID int64, id string) bool {
	var one int
	err := s.Store.R.QueryRowContext(ctx, "SELECT 1 FROM kobo_device_tags WHERE device_id = ? AND tag_id = ?", deviceID, id).Scan(&one)
	return err == nil
}

func bookUUIDs(ctx context.Context, tx *sql.Tx) (map[int64]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id, uuid FROM books")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var u string
		if err := rows.Scan(&id, &u); err != nil {
			return nil, err
		}
		out[id] = u
	}
	return out, rows.Err()
}
