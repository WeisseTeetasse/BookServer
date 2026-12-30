package kobo

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unicode/utf16"

	"bookserver/internal/store/storetest"
)

// eventData is an event's ExtraData as a Kobo writes it: a Qt map with a counter before and a name after the times.
func eventData(times ...int64) []byte {
	var b []byte
	u32 := func(n uint32) { b = binary.BigEndian.AppendUint32(b, n) }
	name := func(s string) {
		u := utf16.Encode([]rune(s))
		u32(uint32(2 * len(u)))
		for _, c := range u {
			b = binary.BigEndian.AppendUint16(b, c)
		}
	}
	u32(2)
	name("count")
	u32(3)
	b = append(b, 0)
	u32(uint32(len(times)))
	name("eventTimestamps")
	u32(9)
	b = append(b, 0)
	u32(uint32(len(times)))
	for _, t := range times {
		u32(3)
		b = append(b, 0)
		u32(uint32(t))
	}
	return b
}

func TestEventTimes(t *testing.T) {
	good := eventData(1_770_000_000, 1_770_000_600)
	if got := eventTimes(good); fmt.Sprint(got) != "[1770000000 1770000600]" {
		t.Errorf("times = %v", got)
	}
	if got := eventTimes(good[:len(good)-3]); fmt.Sprint(got) != "[1770000000]" {
		t.Errorf("cut off = %v, want the whole entries only", got)
	}
	for i := range good { // never a crash, wherever it is cut
		eventTimes(good[:i])
	}
	for _, bad := range [][]byte{nil, []byte("x"), eventData()} {
		if got := eventTimes(bad); len(got) != 0 {
			t.Errorf("%q = %v", bad, got)
		}
	}
}

func TestSittings(t *testing.T) {
	const h = 3600
	t0 := time.Date(2026, 5, 1, 20, 0, 0, 0, time.UTC).Unix()
	latest := time.Unix(t0+100*h, 0)
	for _, x := range []struct {
		name           string
		opened, closed []int64
		want           string
	}{
		{"two, out of order", []int64{t0 + 5*h, t0}, []int64{t0 + h, t0 + 6*h}, fmt.Sprint([]sitting{{t0, t0 + h}, {t0 + 5*h, t0 + 6*h}})},
		{"opened twice", []int64{t0, t0 + h}, []int64{t0 + 2*h}, fmt.Sprint([]sitting{{t0 + h, t0 + 2*h}})},
		{"still open", []int64{t0}, nil, "[]"},
		{"closed at once", []int64{t0}, []int64{t0}, "[]"},
		{"opened in the second it was closed", []int64{t0, t0 + 120}, []int64{t0 + 120, t0 + 600}, fmt.Sprint([]sitting{{t0, t0 + 120}, {t0 + 120, t0 + 600}})},
		{"the same from two copies", []int64{t0, t0 + 120, t0, t0 + 120}, []int64{t0 + 120, t0 + 600, t0 + 120, t0 + 600}, fmt.Sprint([]sitting{{t0, t0 + 120}, {t0 + 120, t0 + 600}})},
		{"closed at once, then read", []int64{t0, t0 + 60}, []int64{t0, t0 + 600}, fmt.Sprint([]sitting{{t0 + 60, t0 + 600}})},
		{"closed at once, its closing is no other's", []int64{t0, t0 + h}, []int64{t0, t0 + 2*h}, fmt.Sprint([]sitting{{t0 + h, t0 + 2*h}})},
		{"six hours", []int64{t0}, []int64{t0 + 6*h}, fmt.Sprint([]sitting{{t0, t0 + 6*h}})},
		{"longer", []int64{t0}, []int64{t0 + 6*h + 1}, "[]"},
		{"clock not set", []int64{946684800}, []int64{946684800 + h}, "[]"},
		{"in the future", []int64{t0 + 101*h}, []int64{t0 + 102*h}, "[]"},
	} {
		if got := fmt.Sprint(sittings(x.opened, x.closed, latest)); got != x.want {
			t.Errorf("%s: %s, want %s", x.name, got, x.want)
		}
	}
}

// Importing the same upload twice adds nothing, a later one only what is new.
func TestImportSessions(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	file := filepath.Join(t.TempDir(), "Kobo Reader.sqlite") // a space in the path
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	imported := func(what string, want, total int) {
		t.Helper()
		n, err := ImportSessions(ctx, st, file)
		if err != nil || n != want {
			t.Errorf("%s: %d new sessions (%v), want %d", what, n, err, want)
		}
		if err := st.R.QueryRow(`SELECT count(*) FROM kobo_sessions`).Scan(&n); err != nil || n != total {
			t.Errorf("%s: %d sessions kept (%v), want %d", what, n, err, total)
		}
	}
	exec(`CREATE TABLE Bookmark (x TEXT)`)
	imported("a database without the event list", 0, 0)

	exec(`CREATE TABLE Event (EventType INTEGER, ContentID TEXT, ExtraData BLOB)`)
	t0 := time.Date(2026, 5, 1, 20, 0, 0, 0, time.UTC).Unix()
	exec(`INSERT INTO Event VALUES (1020, 'a', ?), (1021, 'a', ?), (1020, 'b', ?), (1021, 'b', ?), (3, 'a', ?), (1020, 'c', NULL)`,
		eventData(t0, t0+7200), eventData(t0+3600, t0+9000), eventData(t0), eventData(t0+60), eventData(t0))
	imported("first upload", 3, 3)
	imported("the same again", 0, 3)
	exec(`UPDATE Event SET ExtraData = ? WHERE EventType = 1020 AND ContentID = 'a'`, eventData(t0, t0+7200, t0+20000))
	exec(`UPDATE Event SET ExtraData = ? WHERE EventType = 1021 AND ContentID = 'a'`, eventData(t0+3600, t0+9000, t0+20500))
	imported("a later one", 1, 4)

	if err := os.WriteFile(file+".txt", []byte("not a database, only some text that is long enough"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := ImportSessions(ctx, st, file+".txt"); err == nil {
		t.Errorf("not a database: %d sessions and no error", n)
	}
}
