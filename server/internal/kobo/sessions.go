package kobo

// Times of day. The sync reports how long a book was read, not when; the
// Kobo's own database keeps a list of the moments each book was opened and
// closed. It comes with the owner's upload of KoboReader.sqlite.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"time"
	"unicode/utf16"

	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// Event types of a Kobo's Event table.
const (
	eventOpened = 1020
	eventClosed = 1021
)

// maxSitting is the longest time from opening to closing a book that is taken
// for reading. A book left open is closed by the Kobo's sleep long before.
const maxSitting = 6 * time.Hour

type sitting struct{ from, to int64 }

// ImportSessions copies when books were read from a Kobo's database into
// kobo_sessions and returns how many sessions are new. Importing the same or
// a later copy again adds only what is not known yet. A database without the
// event list has none.
func ImportSessions(ctx context.Context, st *store.Store, file string) (int, error) {
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(file)+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var has int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'Event'`).Scan(&has); err != nil || has == 0 {
		return 0, err
	}
	rows, err := db.QueryContext(ctx, `SELECT EventType, ContentID, CAST(ExtraData AS BLOB) FROM Event
		WHERE EventType IN (?, ?) AND ContentID IS NOT NULL AND ExtraData IS NOT NULL`, eventOpened, eventClosed)
	if err != nil {
		return 0, fmt.Errorf("read the Kobo's events: %w", err)
	}
	defer rows.Close()
	opened, closed := map[string][]int64{}, map[string][]int64{}
	for rows.Next() {
		var kind int
		var volume string
		var data []byte
		if err := rows.Scan(&kind, &volume, &data); err != nil {
			return 0, err
		}
		if kind == eventOpened {
			opened[volume] = append(opened[volume], eventTimes(data)...)
		} else {
			closed[volume] = append(closed[volume], eventTimes(data)...)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	added := 0
	latest := time.Now().Add(24 * time.Hour)
	err = st.InTx(ctx, func(_ *dbq.Queries, tx *sql.Tx) error {
		for volume, from := range opened {
			for _, x := range sittings(from, closed[volume], latest) {
				res, err := tx.ExecContext(ctx, `INSERT INTO kobo_sessions (volume, started_at, ended_at) VALUES (?, ?, ?)
					ON CONFLICT DO NOTHING`, volume, x.from, x.to)
				if err != nil {
					return err
				}
				n, _ := res.RowsAffected()
				added += int(n)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	slog.InfoContext(ctx, fmt.Sprintf("Imported %d reading session(s) from a Kobo database.", added), "code", "KOB-170")
	return added, nil
}

// sittings pairs every opening with the closing that follows it before the
// next opening. Openings without one, and times from before the Kobo's clock
// was set (it starts in 2000), are left out. A closing belongs to one opening:
// a book opened again in the second it was closed goes on to the next one.
func sittings(opened, closed []int64, latest time.Time) []sitting {
	opened, closed = slices.Compact(slices.Sorted(slices.Values(opened))), slices.Compact(slices.Sorted(slices.Values(closed)))
	clockSet := time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	var out []sitting
	next := 0 // the first closing not used yet
	for i, from := range opened {
		if from < clockSet || from > latest.Unix() {
			continue
		}
		for next < len(closed) && closed[next] < from {
			next++
		}
		if next == len(closed) {
			break
		}
		to := closed[next]
		if i+1 < len(opened) && to > opened[i+1] {
			continue
		}
		next++
		if to == from || time.Duration(to-from)*time.Second > maxSitting {
			continue
		}
		out = append(out, sitting{from, to})
	}
	return out
}

// eventTimes reads the "eventTimestamps" list out of an event's ExtraData, a
// Qt QVariantMap: the name in UTF-16, then the type (9, a list), a null flag
// and the length, then per entry its type (3, unsigned), a null flag and the
// Unix time, all big-endian. Anything else gives no times.
func eventTimes(data []byte) []int64 {
	const typeList, typeUint, entry = 9, 3, 9 // entry: bytes of a header, and of a list entry
	var name []byte
	for _, u := range utf16.Encode([]rune("eventTimestamps")) {
		name = binary.BigEndian.AppendUint16(name, u)
	}
	i := bytes.Index(data, name)
	if i < 0 {
		return nil
	}
	data = data[i+len(name):]
	if len(data) < entry || binary.BigEndian.Uint32(data) != typeList {
		return nil
	}
	n := int(binary.BigEndian.Uint32(data[5:]))
	data = data[entry:]
	var out []int64
	for ; n > 0 && len(data) >= entry && binary.BigEndian.Uint32(data) == typeUint; n-- {
		out = append(out, int64(binary.BigEndian.Uint32(data[5:])))
		data = data[entry:]
	}
	return out
}
