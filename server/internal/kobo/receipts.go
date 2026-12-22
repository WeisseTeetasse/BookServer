package kobo

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"bookserver/internal/store/dbq"
)

// Receipts: how the server knows what a Kobo has.
//
// A sync answer can get lost on the way (Wi-Fi drops, the Kobo falls asleep).
// So what an answer holds is first only on the way (kobo_sync_pending), under
// the receipt number in the answer's sync token. A Kobo keeps the token of the
// last answer it got, so its next sync says which one that was: everything up
// to that receipt moves to what the device has (kobo_device_books and
// kobo_device_tags), everything after it was lost and is worked out again.

// The sync token carries the Kobo store's own token (to pass on to the store)
// and the receipt; the rest lives in the database per device.
const tokenPrefix = "BS1."

type syncToken struct {
	Store string `json:"store,omitempty"` // the Kobo store's sync token
	// Receipt numbers the answer the token came with. Tokens from before
	// receipts (2026-12-19) have none.
	Receipt *int64 `json:"r,omitempty"`

	ours bool // a token this server made, not the store's or none
}

// maxReceipt is far above any real receipt; a token beyond it is broken.
const maxReceipt = 1 << 53

func parseToken(h string) syncToken {
	if !strings.HasPrefix(h, tokenPrefix) {
		if strings.Contains(h, ".") {
			return syncToken{Store: h} // the Kobo synced with the store before
		}
		return syncToken{}
	}
	data, err := base64.RawURLEncoding.DecodeString(h[len(tokenPrefix):])
	if err != nil {
		return syncToken{}
	}
	var t syncToken
	if json.Unmarshal(data, &t) != nil || t.Receipt != nil && (*t.Receipt < 1 || *t.Receipt > maxReceipt) {
		return syncToken{}
	}
	t.ours = true
	return t
}

func (t syncToken) String() string {
	data, _ := json.Marshal(t)
	return tokenPrefix + base64.RawURLEncoding.EncodeToString(data)
}

// resolveToken settles what the device's last answers brought, going by the
// token it syncs with. Afterwards nothing is on the way and the confirmed
// tables are what the device has. Call it under the device lock.
func (s *Service) resolveToken(ctx context.Context, dev Device, tok syncToken) error {
	stale := false
	err := s.Store.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
		var issued int64
		var confirmed sql.NullInt64
		if err := tx.QueryRowContext(ctx, "SELECT sync_issued, sync_confirmed FROM kobo_devices WHERE id = ?", dev.ID).
			Scan(&issued, &confirmed); err != nil {
			return err
		}
		switch {
		case !tok.ours:
			return startFresh(ctx, tx, dev.ID, issued)
		case tok.Receipt == nil && !confirmed.Valid:
			// A token from before receipts: what was recorded as sent then counts.
			return dropPending(ctx, tx, dev.ID)
		case tok.Receipt == nil || confirmed.Valid && *tok.Receipt < confirmed.Int64:
			// The Kobo went back to an old token (say, a restored backup).
			stale = true
			return startFresh(ctx, tx, dev.ID, issued)
		case *tok.Receipt > issued:
			// This database went back (a restored backup). Later receipts go
			// above the Kobo's, so that its old one never confirms them.
			stale = true
			return startFresh(ctx, tx, dev.ID, *tok.Receipt)
		}
		return confirm(ctx, tx, dev.ID, *tok.Receipt)
	})
	if err != nil {
		return err
	}
	switch {
	case stale:
		slog.Warn(fmt.Sprintf("Kobo %q synced from a point BookServer does not know (a restored backup?); it gets every book and collection again.", dev.Name),
			"code", "KOB-233", "device", dev.ID)
	case !tok.ours:
		slog.Info(fmt.Sprintf("Kobo %q synced without a BookServer sync token (it is new, or was reset or signed out); it gets every book and collection.", dev.Name),
			"code", "KOB-111", "device", dev.ID)
	}
	return nil
}

// startFresh forgets what the device has, so that this sync sends every book
// and collection again. Books removed on the device stay off it.
func startFresh(ctx context.Context, tx *sql.Tx, deviceID, issued int64) error {
	if err := dropPending(ctx, tx, deviceID); err != nil {
		return err
	}
	for _, q := range []string{
		"DELETE FROM kobo_device_books WHERE device_id = ? AND archived = 0",
		"DELETE FROM kobo_device_tags WHERE device_id = ?",
		"DELETE FROM kobo_device_covers WHERE device_id = ?",
	} {
		if _, err := tx.ExecContext(ctx, q, deviceID); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "UPDATE kobo_devices SET sync_issued = ?, sync_confirmed = NULL WHERE id = ?", issued, deviceID)
	return err
}

func dropPending(ctx context.Context, tx *sql.Tx, deviceID int64) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM kobo_sync_pending WHERE device_id = ?", deviceID)
	return err
}

// confirm records everything up to receipt as on the device and drops the rest.
// A book whose Finished arrived, and that the device has reported as Reading
// since (reading.go, maybeNew), was opened again there.
func confirm(ctx context.Context, tx *sql.Tx, deviceID, receipt int64) error {
	type row struct {
		kind, item, op  string
		version, status sql.NullString
		file            sql.NullString
		sentAt          time.Time
		openedAt        sql.NullTime
		placeAt         sql.NullTime
	}
	rows, err := tx.QueryContext(ctx, `SELECT kind, item, op, version, file_sha256, kobo_status, sent_at, opened_at, place_at FROM kobo_sync_pending
		WHERE device_id = ? AND receipt <= ? ORDER BY receipt, op IN ('status', 'place')`, deviceID, receipt)
	if err != nil {
		return err
	}
	defer rows.Close()
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.kind, &r.item, &r.op, &r.version, &r.file, &r.status, &r.sentAt, &r.openedAt, &r.placeAt); err != nil {
			return err
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range got {
		var err error
		switch r.kind + " " + r.op {
		case "book put":
			// What the device said itself since then wins: a removal there
			// (archived) and its own reading status.
			_, err = tx.ExecContext(ctx, `INSERT INTO kobo_device_books (device_id, book_uuid, version, file_sha256, archived, kobo_status, synced_at, opened_at, place_at)
				VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?)
				ON CONFLICT (device_id, book_uuid) DO UPDATE SET version = excluded.version, file_sha256 = excluded.file_sha256,
					synced_at = excluded.synced_at`,
				deviceID, r.item, r.version, r.file, r.status, r.sentAt, r.openedAt, r.placeAt)
		case "book delete":
			if _, err = tx.ExecContext(ctx, "DELETE FROM kobo_device_covers WHERE device_id = ? AND book_uuid = ?", deviceID, r.item); err == nil {
				_, err = tx.ExecContext(ctx, "DELETE FROM kobo_device_books WHERE device_id = ? AND book_uuid = ?", deviceID, r.item)
			}
		case "book status":
			_, err = tx.ExecContext(ctx, `UPDATE kobo_device_books SET kobo_status = ?, opened_at = COALESCE(?, opened_at)
				WHERE device_id = ? AND book_uuid = ?`, r.status, r.openedAt, deviceID, r.item)
		case "book place": // kobo_status: what the device said since, else Reading
			_, err = tx.ExecContext(ctx, `UPDATE kobo_device_books SET kobo_status = ?, place_at = ?, opened_at = COALESCE(?, opened_at)
				WHERE device_id = ? AND book_uuid = ?`, r.status, r.placeAt, r.openedAt, deviceID, r.item)
		case "tag put":
			_, err = tx.ExecContext(ctx, `INSERT INTO kobo_device_tags (device_id, tag_id, version) VALUES (?, ?, ?)
				ON CONFLICT (device_id, tag_id) DO UPDATE SET version = excluded.version`, deviceID, r.item, r.version)
		case "tag delete":
			_, err = tx.ExecContext(ctx, "DELETE FROM kobo_device_tags WHERE device_id = ? AND tag_id = ?", deviceID, r.item)
		}
		if err != nil {
			return err
		}
	}
	if err := dropPending(ctx, tx, deviceID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE kobo_devices SET sync_confirmed = ? WHERE id = ?", receipt, deviceID)
	return err
}

// answer collects what one sync answer sends, under its receipt.
type answer struct {
	tx      *sql.Tx
	device  int64
	receipt int64
	at      time.Time
}

func (a answer) send(ctx context.Context, kind, item, op, version, status string) error {
	return a.record(ctx, kind, item, op, version, "", status, nil)
}

// put sends a book, new or changed; file is the SHA-256 of the file it has, and
// place the time of the web reader's place that goes with it (nil: none).
func (a answer) put(ctx context.Context, bookUUID, version, file, status string, place *time.Time) error {
	return a.record(ctx, "book", bookUUID, "put", version, file, status, place)
}

// place sends where a book was read on in the web reader.
func (a answer) place(ctx context.Context, bookUUID string, at time.Time) error {
	return a.record(ctx, "book", bookUUID, "place", "", "", "Reading", &at)
}

func (a answer) record(ctx context.Context, kind, item, op, version, file, status string, place *time.Time) error {
	null := func(v string) sql.NullString { return sql.NullString{String: v, Valid: v != ""} }
	_, err := a.tx.ExecContext(ctx, `INSERT INTO kobo_sync_pending (device_id, receipt, kind, item, op, version, file_sha256, kobo_status, sent_at, place_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, a.device, a.receipt, kind, item, op, null(version), null(file), null(status), a.at, place)
	return err
}
