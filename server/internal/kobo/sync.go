package kobo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"bookserver/internal/epub"
	"bookserver/internal/store"
)

// syncBatch is how many books one sync response carries; the Kobo asks
// again while the response says "continue".
const syncBatch = 100

type deviceBook struct {
	Version    string
	File       string // SHA-256 of the file it was sent; "" = not known
	Archived   bool
	KoboStatus string
	Ahead      bool      // opened on this Kobo since the book got its status here (aheadSQL)
	PlaceAt    time.Time // of the web reader's place it has; zero: none
}

// librarySync works out what the device needs: new and changed books,
// books to remove, "Finished" states and collections. It records them as on
// the way, under the receipt for this answer's token (receipts.go); tok, the
// token the device came with, says which earlier answers arrived. more=true
// when there is more than one batch.
func (s *Service) librarySync(ctx context.Context, dev Device, base string, tok syncToken) (entries []obj, receipt int64, more bool, err error) {
	lock := s.deviceLock(dev.ID)
	lock.Lock()
	defer lock.Unlock()

	// On its own: what the device confirmed stays true if the rest fails.
	if err := s.resolveToken(ctx, dev, tok); err != nil {
		return nil, 0, false, err
	}

	// Every book goes to every Kobo (owner's rule: no per-device choice).
	ids, err := s.Store.BookIDs(ctx)
	if err != nil {
		return nil, 0, false, err
	}
	books, err := s.Store.LoadBookMeta(ctx, ids)
	if err != nil {
		return nil, 0, false, err
	}
	readings, err := s.koboReadings(ctx)
	if err != nil {
		return nil, 0, false, err
	}

	allPlaces, err := loadPlaces(ctx, s.Store.R, "")
	if err != nil {
		return nil, 0, false, err
	}
	// Where a book was read on in the web reader, and when it came there.
	webPlace := func(b *store.BookMeta) *time.Time {
		if kr := readings[b.ID]; kr != nil && kr.Source == webKey && kr.Status == "Reading" && b.Reading.Status == "reading" {
			return ptr(allPlaces[b.ID].at(kr))
		}
		return nil
	}
	for _, b := range books {
		if kr := allPlaces[b.ID].reading(readings[b.ID], b.Reading); kr != nil {
			readings[b.ID] = kr
		}
	}

	now := time.Now().UTC()
	tx, err := s.Store.W.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, false, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, "SELECT sync_issued + 1 FROM kobo_devices WHERE id = ?", dev.ID).Scan(&receipt); err != nil {
		return nil, 0, false, err
	}
	out := answer{tx: tx, device: dev.ID, receipt: receipt, at: now}
	has, err := deviceBooks(ctx, tx, dev.ID)
	if err != nil {
		return nil, 0, false, err
	}
	covers, err := deviceCovers(ctx, tx, dev.ID, "")
	if err != nil {
		return nil, 0, false, err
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
	for u, db := range has {
		if wanted[u] || full() {
			continue
		}
		if db.Archived {
			// Already off the device: nothing to send, nothing to confirm.
			if _, err := tx.ExecContext(ctx, "DELETE FROM kobo_device_books WHERE device_id = ? AND book_uuid = ?", dev.ID, u); err != nil {
				return nil, 0, false, err
			}
			continue
		}
		entries = append(entries, obj{"ChangedEntitlement": obj{"BookEntitlement": removedEntitlement(u)}})
		if err := out.send(ctx, "book", u, "delete", "", ""); err != nil {
			return nil, 0, false, err
		}
		n++
	}

	// New and changed books, and books whose large cover the device lacks.
	mayAsk, err := s.coverTrial(ctx)
	if err != nil {
		return nil, 0, false, err
	}
	coversAsked, newCovers := 0, false
	for _, b := range books {
		if full() {
			break
		}
		_, file, ok := servedFile(b)
		if !ok {
			continue // KEPUB not made yet; it comes with a later sync
		}
		v := bookVersion(b)
		db, known := has[b.UUID]
		switch {
		case !known:
			r := s.withPlace(b, seedReading(b, readings[b.ID]))
			entries = append(entries, obj{"NewEntitlement": obj{
				"BookEntitlement": entitlement(b, false),
				"BookMetadata":    metadata(b, base, imageID(b)),
				"ReadingState":    readingStateJSON(b, r),
			}})
			if err := out.put(ctx, b.UUID, v, file.SHA256, r.Status, webPlace(b)); err != nil {
				return nil, 0, false, err
			}
			if err := offerCover(ctx, tx, dev.ID, b, true, now); err != nil {
				return nil, 0, false, err
			}
			n++
		case db.Archived:
			// Removed on the device: stays off it.
		case db.Version != v:
			// A Kobo takes a known book's details (title, authors, cover id, ...)
			// only from ChangedProductMetadata; ChangedEntitlement tells it to
			// look at the file and the cover again and leaves the details as
			// they were (Libra 2, 2026-12-22 and 24). It shows them once the
			// book list is left.
			cover := covers[b.UUID]
			changed := obj{
				"BookEntitlement": entitlement(b, false),
				"BookMetadata":    metadata(b, base, cover.id(b)),
			}
			if db.File != file.SHA256 {
				entries = append(entries, obj{"ChangedEntitlement": changed})
			}
			entries = append(entries, obj{"ChangedProductMetadata": changed})
			if err := out.put(ctx, b.UUID, v, file.SHA256, db.KoboStatus, nil); err != nil {
				return nil, 0, false, err
			}
			if !cover.current(b) && b.CoverVersion > 0 {
				if err := offerCover(ctx, tx, dev.ID, b, false, now); err != nil {
					return nil, 0, false, err
				}
				newCovers = newCovers || mayAsk(b.UUID)
			}
			n++
		case covers[b.UUID].due(b, now) && mayAsk(b.UUID):
			// It has the cover's id but not the picture. With the details, in
			// case it never got that id: then the next request works.
			ask := obj{
				"BookEntitlement": entitlement(b, false),
				"BookMetadata":    metadata(b, base, covers[b.UUID].id(b)),
			}
			entries = append(entries, obj{"ChangedEntitlement": ask}, obj{"ChangedProductMetadata": ask})
			if err := askCover(ctx, tx, dev.ID, b.UUID, now); err != nil {
				return nil, 0, false, err
			}
			coversAsked++
			n++
		case covers[b.UUID].ImageID == "" && b.CoverVersion > 0:
			if err := oldCover(ctx, tx, dev.ID, b, now); err != nil {
				return nil, 0, false, err
			}
		}
	}

	if !more {
		// Books read elsewhere (e.g. on Hardcover) become Finished.
		for _, b := range books {
			db, known := has[b.UUID]
			if !known || db.Archived || b.Reading.Status != "read" || db.KoboStatus == "Finished" || db.Ahead {
				continue
			}
			r := koboReading{Status: "Finished", ProgressPercent: ptr(100.0), TimesStarted: 1, LastModified: now}
			if kr, ok := readings[b.ID]; ok {
				r.TimesStarted = max(kr.TimesStarted, 1)
				r.Location = kr.Location
			}
			entries = append(entries, obj{"ChangedReadingState": obj{"ReadingState": readingStateJSON(b, r)}})
			if err := out.send(ctx, "book", b.UUID, "status", "", r.Status); err != nil {
				return nil, 0, false, err
			}
		}

		// Books read on in the web reader: the Kobo asks whether to go there
		// when they are opened (see newerFor).
		for _, b := range books {
			db, known := has[b.UUID]
			at := webPlace(b)
			if !known || db.Archived || at == nil || !at.After(db.PlaceAt) {
				continue
			}
			r := allPlaces[b.ID].newerFor(dev, s.withPlace(b, seedReading(b, readings[b.ID])))
			if len(r.Location) == 0 {
				continue // a place without a name would open the book at its start
			}
			entries = append(entries, obj{"ChangedReadingState": obj{"ReadingState": readingStateJSON(b, r)}})
			if err := out.place(ctx, b.UUID, *at); err != nil {
				return nil, 0, false, err
			}
		}

		tags, err := s.tagEntries(ctx, out)
		if err != nil {
			return nil, 0, false, err
		}
		entries = append(entries, tags...)
	}

	if _, err := tx.ExecContext(ctx, "UPDATE kobo_devices SET last_sync_at = ?, sync_issued = ? WHERE id = ?", now, receipt, dev.ID); err != nil {
		return nil, 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, false, err
	}
	if coversAsked > 0 {
		slog.Info(fmt.Sprintf("Kobo %q has no saved cover for %d book(s); it is asked to fetch them.", dev.Name, coversAsked),
			"code", "KOB-112", "device", dev.ID)
	}
	// The Kobo fetches a changed cover only when asked under the id it got in
	// this answer: another round follows at once.
	return entries, receipt, more || newCovers, nil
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
		// Not its position: the book went from read or unread to being read in
		// the library, and the last reading's place is not where this one is.
		r.TimesStarted = kr.TimesStarted
	}
	if status != "ReadyToRead" && r.TimesStarted == 0 {
		r.TimesStarted = 1
	}
	if r.ProgressPercent == nil {
		switch {
		case status == "Finished":
			r.ProgressPercent = ptr(100.0)
		case b.Reading.Progress.Valid:
			// E.g. progress taken over from Hardcover once; withPlace adds
			// where in the book that is.
			r.ProgressPercent = ptr(b.Reading.Progress.Float64 * 100)
			if r.ContentPercent == nil {
				r.ContentPercent = r.ProgressPercent
			}
		}
	}
	return r
}

// withPlace gives a state that has only a percentage the exact place for it. A
// Kobo shows the percentage but opens a book without a place at its start
// (seen on a Libra 2, 2026-12-19). When the book file has no such place the
// state stays as it is.
func (s *Service) withPlace(b *store.BookMeta, r koboReading) koboReading {
	format, f, ok := servedFile(b)
	if !ok || format != "kepub" || r.Status != "Reading" || len(r.Location) > 0 && string(r.Location) != "null" ||
		r.ProgressPercent == nil || *r.ProgressPercent <= 0 {
		return r
	}
	book, err := epub.Open(filepath.Join(s.Paths.Root, f.Path))
	if err != nil {
		slog.Warn("Could not look up the reading position in the book file; the Kobo will open the book at its start", "code", "KOB-242", "book", b.ID, "err", err)
		return r
	}
	defer book.Close()
	p, ok := book.KoboPlace(*r.ProgressPercent / 100)
	if !ok {
		return r
	}
	r.Location, _ = json.Marshal(obj{"Value": p.Span, "Type": "KoboSpan", "Source": p.File})
	r.ContentPercent = ptr(p.InFile * 100) // the place in the file, not in the book
	return r
}

// aheadSQL tells whether a book's row db (kobo_device_books, kobo_sync_pending)
// was opened on the Kobo after the book got its status in the library. The
// Kobo then knows better: it is a look, or a reread not said to be one yet.
const aheadSQL = `db.opened_at IS NOT NULL AND db.kobo_status = 'Reading' AND db.opened_at >= COALESCE((
	SELECT rc.changed_at FROM reading_changes rc JOIN books b ON b.id = rc.book_id
	WHERE b.uuid = %s AND rc.field = 'status'), '')`

// deviceBooks lists the books the device has, as it confirmed them.
func deviceBooks(ctx context.Context, tx *sql.Tx, deviceID int64) (map[string]deviceBook, error) {
	rows, err := tx.QueryContext(ctx, `SELECT db.book_uuid, db.version, COALESCE(db.file_sha256, ''), db.archived, COALESCE(db.kobo_status, ''), db.place_at,
			`+fmt.Sprintf(aheadSQL, "db.book_uuid")+`
		FROM kobo_device_books db WHERE db.device_id = ?`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]deviceBook{}
	for rows.Next() {
		var u string
		var db deviceBook
		var place sql.NullTime
		if err := rows.Scan(&u, &db.Version, &db.File, &db.Archived, &db.KoboStatus, &place, &db.Ahead); err != nil {
			return nil, err
		}
		db.PlaceAt = place.Time
		out[u] = db
	}
	return out, rows.Err()
}

// booksOnDevice lists the books the device has once this answer arrives:
// confirmed and not removed on it, plus and minus what the answer sends. A
// book whose KEPUB is still being made is not one.
func booksOnDevice(ctx context.Context, a answer) (map[string]bool, error) {
	rows, err := a.tx.QueryContext(ctx, `SELECT book_uuid FROM kobo_device_books WHERE device_id = ?1 AND archived = 0
			AND book_uuid NOT IN (SELECT item FROM kobo_sync_pending WHERE device_id = ?1 AND receipt = ?2 AND kind = 'book' AND op = 'delete')
		UNION
		SELECT item FROM kobo_sync_pending WHERE device_id = ?1 AND receipt = ?2 AND kind = 'book' AND op = 'put'`, a.device, a.receipt)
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
func (s *Service) tagEntries(ctx context.Context, a answer) ([]obj, error) {
	tx := a.tx
	onDevice, err := booksOnDevice(ctx, a)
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
	trows, err := tx.QueryContext(ctx, "SELECT tag_id, version FROM kobo_device_tags WHERE device_id = ?", a.device)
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
	if err := trows.Err(); err != nil {
		return nil, err
	}

	var out []obj
	seen := map[string]bool{}
	for _, sh := range shelves {
		id := tagID(sh.id)
		seen[id] = true
		data, _ := json.Marshal([]any{tagFormat, sh.name, sh.books})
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
		out = append(out, obj{key: tagJSON(id, sh.name, sh.created, a.at, sh.books)})
		if err := a.send(ctx, "tag", id, "put", v, ""); err != nil {
			return nil, err
		}
	}
	for id := range sentTags {
		if seen[id] {
			continue
		}
		out = append(out, obj{"DeletedTag": obj{"Tag": obj{"Id": id, "LastModified": ts(a.at)}}})
		if err := a.send(ctx, "tag", id, "delete", "", ""); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// isOurTag reports whether a Kobo tag id belongs to one of our shelves: the
// device has the collection or it is on the way.
func (s *Service) isOurTag(ctx context.Context, deviceID int64, id string) bool {
	var one int
	err := s.Store.R.QueryRowContext(ctx, `SELECT 1 FROM kobo_device_tags WHERE device_id = ?1 AND tag_id = ?2
		UNION ALL SELECT 1 FROM kobo_sync_pending WHERE device_id = ?1 AND kind = 'tag' AND item = ?2 AND op = 'put'`, deviceID, id).Scan(&one)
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
