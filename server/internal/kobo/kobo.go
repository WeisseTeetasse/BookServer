// Package kobo lets Kobo eReaders sync with the library.
//
// A Kobo talks to the Kobo store at the address in its configuration
// (api_endpoint in "Kobo eReader.conf"). Pointing that address at
// /kobo-sync/<token> on this server makes the Kobo ask us instead: we answer
// library sync, book downloads, covers and reading state for the library's
// books, and pass everything else on to the real Kobo store (when the store
// proxy is on), so purchases, the store and Kobo Plus keep working and the
// store's books sync alongside ours.
//
// The protocol follows what Calibre-Web (cps/kobo.py) and Komga answer; this
// is an independent implementation, no code is copied.
//
// Rules (decided by the user, 2026-12-15):
//   - Every book goes to every Kobo, and every shelf as a collection.
//   - Books are sent as KEPUB (internal/kepub makes them right after import);
//     a book whose conversion failed is sent as EPUB.
//   - Reading progress comes only from where books are read: the Kobos and the
//     web reader, which follows the same rules (2026-12-22, web.go). The newest
//     place wins (places.go).
//   - The server sends a Kobo a book's reading state when it first sends the
//     book (so a new Kobo starts where the last one was), when the book was read
//     on in the web reader, and "Finished" when a book became read elsewhere
//     (e.g. marked read on Hardcover).
//   - Opening a book is not reading it (2026-12-22): see looks.go.
//   - Shelves go to the Kobo as collections, one way.
//   - Highlights made in the web reader can go to the Kobo (web_highlights.go);
//     off until the owner turns it on.
//   - Removing a book on the Kobo never deletes it from the library; a book
//     deleted from the library is removed from the Kobo.
//   - Each Kobo has its own token and sync state.
package kobo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/review"
	"bookserver/internal/store"
)

// Prefix is where the Kobo protocol is served: a device's api_endpoint is
// http://<server>:<port>/kobo-sync/<token>. (/kobo is the web page.)
const Prefix = "/kobo-sync/"

// StoreURL is the real Kobo store API.
const StoreURL = "https://storeapi.kobo.com"

// Settings keys (settings table).
const (
	settingProxy     = "kobo.proxy" // "0" turns the store proxy off
	settingReading   = "kobo.readingMinutes"
	settingReread    = "kobo.rereadMinutes"
	settingResources = "kobo.resources" // last initialization resources from the store
)

type Service struct {
	Store *store.Store
	Paths config.Paths

	// Library publishes a library event (the API's NotifyLibrary); a Kobo or
	// the web reader only ever changes how far a book was read ("reading").
	Library func(action string, ids []int64)
	// Changed tells UIs that devices changed (a sync). May be nil.
	Changed func()
	// ReadingChanged is called after a Kobo changed books' reading state,
	// so they can go on to Hardcover. May be nil.
	ReadingChanged func(ctx context.Context, bookIDs []int64)
	// Highlights keeps the Kobos' highlights, notes and bookmarks. May be nil.
	Highlights Annotations
	// PlaceChanged tells UIs that a book's place moved (the web reader). May be nil.
	PlaceChanged func(bookID int64)

	// Review announces the rating prompts of finished books. May be nil.
	Review *review.Queue

	// ListenAddr is the server's listen address (for the sync addresses).
	ListenAddr string

	// PublicURL is the address Kobos reach the server at, such as
	// "http://192.0.2.3:8200" (see ParsePublicURL). "" = worked out from
	// each request (baseURL).
	PublicURL string

	// StoreURL overrides the Kobo store address (tests).
	StoreURL string
	Client   *http.Client

	// WebSendTime replaces how long a sync waits for web highlights (tests).
	WebSendTime time.Duration

	measures measures // page files places were last looked up in (places.go)

	syncMu  sync.Map   // device id -> *sync.Mutex: one sync per device at a time
	uploads sync.Map   // book id -> *bookUploads: highlight uploads, see beginUpload
	webSend sync.Mutex // held while web highlights go to Kobo's cloud
}

func (s *Service) storeURL() string {
	if s.StoreURL != "" {
		return s.StoreURL
	}
	return StoreURL
}

func (s *Service) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse // pass redirects on to the Kobo
	}}
}

// ---- settings ----

type Settings struct {
	// ProxyStore passes requests the server does not answer on to the Kobo
	// store (on by default).
	ProxyStore bool `json:"proxyStore"`
	// Highlights: Kobos send their highlights, notes and bookmarks to the
	// server (on by default).
	Highlights bool `json:"highlights"`
	// ReadingMinutes is how long a book to read has to be open on a Kobo on
	// one day to be one that is being read.
	ReadingMinutes int64 `json:"readingMinutes"`
	// RereadMinutes is how long a read or given-up book has to be open on one
	// day before the review page asks whether it is being read again.
	RereadMinutes int64 `json:"rereadMinutes"`
	// WebHighlights: which highlights made in the web reader go to the Kobo
	// (WebHighlightsOff by default), and of which book with WebHighlightsBook.
	WebHighlights     string `json:"webHighlights"`
	WebHighlightsBook int64  `json:"webHighlightsBook"`
}

// How long a look into a book may last (owner, 2026-12-22), and what can be set.
const (
	DefaultReadingMinutes = 5
	DefaultRereadMinutes  = 30
	MaxLookMinutes        = 240
)

// ErrBadMinutes refuses a mark no day can reach, or none at all.
var ErrBadMinutes = fmt.Errorf("the minutes must be from 1 to %d", MaxLookMinutes)

func (s *Service) Settings(ctx context.Context) (Settings, error) {
	v, err := s.setting(ctx, settingProxy)
	if err != nil {
		return Settings{}, err
	}
	h, err := s.setting(ctx, settingHighlights)
	if err != nil {
		return Settings{}, err
	}
	st := Settings{ProxyStore: v != "0", Highlights: h != "0", ReadingMinutes: DefaultReadingMinutes, RereadMinutes: DefaultRereadMinutes}
	for key, to := range map[string]*int64{settingReading: &st.ReadingMinutes, settingReread: &st.RereadMinutes} {
		v, err := s.setting(ctx, key)
		if err != nil {
			return Settings{}, err
		}
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 1 && n <= MaxLookMinutes {
			*to = n
		}
	}
	w, err := s.setting(ctx, settingWebHighlights)
	if err != nil {
		return Settings{}, err
	}
	st.WebHighlights, st.WebHighlightsBook = parseWebHighlights(w)
	return st, nil
}

func (s *Service) SetSettings(ctx context.Context, st Settings) error {
	for _, n := range []int64{st.ReadingMinutes, st.RereadMinutes} {
		if n < 1 || n > MaxLookMinutes {
			return ErrBadMinutes
		}
	}
	cur, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	// The chosen book may be gone by now: that is no reason to refuse another setting.
	if st.WebHighlights != cur.WebHighlights || st.WebHighlightsBook != cur.WebHighlightsBook {
		if err := s.checkWebHighlights(ctx, st.WebHighlights, st.WebHighlightsBook); err != nil {
			return err
		}
	}
	for key, n := range map[string]int64{settingReading: st.ReadingMinutes, settingReread: st.RereadMinutes} {
		if err := s.putSetting(ctx, key, strconv.FormatInt(n, 10)); err != nil {
			return err
		}
	}
	onOff := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	if err := s.putSetting(ctx, settingProxy, onOff(st.ProxyStore)); err != nil {
		return err
	}
	if err := s.putSetting(ctx, settingHighlights, onOff(st.Highlights)); err != nil {
		return err
	}
	return s.setWebHighlights(ctx, st.WebHighlights, st.WebHighlightsBook)
}

func (s *Service) setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.Store.R.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Service) putSetting(ctx context.Context, key, value string) error {
	_, err := s.Store.W.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, time.Now().UTC())
	return err
}

// ---- devices ----

type Device struct {
	ID         int64      `json:"id"`
	Token      string     `json:"token"`
	Name       string     `json:"name"`
	UserAgent  string     `json:"userAgent"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastSyncAt *time.Time `json:"lastSyncAt"`
	BookCount  int        `json:"bookCount"` // books on the device or on the way to it, not removed
	// KoboDeviceID is the Kobo's own id (x-kobo-deviceid header).
	KoboDeviceID string `json:"-"`
}

var ErrNotFound = errors.New("not found")

const deviceCols = `d.id, d.token, d.name, COALESCE(d.user_agent, ''), d.created_at, d.last_sync_at,
	(SELECT COUNT(*) FROM kobo_device_books db WHERE db.device_id = d.id AND db.archived = 0 AND NOT EXISTS (
		SELECT 1 FROM kobo_sync_pending p WHERE p.device_id = d.id AND p.kind = 'book' AND p.item = db.book_uuid AND p.op = 'delete')) +
	(SELECT COUNT(*) FROM kobo_sync_pending p WHERE p.device_id = d.id AND p.kind = 'book' AND p.op = 'put' AND NOT EXISTS (
		SELECT 1 FROM kobo_device_books db WHERE db.device_id = d.id AND db.book_uuid = p.item)),
	COALESCE(d.kobo_device_id, '')`

func scanDevice(sc interface{ Scan(...any) error }) (Device, error) {
	var d Device
	var last sql.NullTime
	if err := sc.Scan(&d.ID, &d.Token, &d.Name, &d.UserAgent, &d.CreatedAt, &last, &d.BookCount, &d.KoboDeviceID); err != nil {
		return d, err
	}
	if last.Valid {
		d.LastSyncAt = &last.Time
	}
	return d, nil
}

func (s *Service) Devices(ctx context.Context) ([]Device, error) {
	rows, err := s.Store.R.QueryContext(ctx, "SELECT "+deviceCols+" FROM kobo_devices d ORDER BY d.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Service) Device(ctx context.Context, id int64) (Device, error) {
	d, err := scanDevice(s.Store.R.QueryRowContext(ctx, "SELECT "+deviceCols+" FROM kobo_devices d WHERE d.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// DeviceByToken finds the device of a sync URL.
func (s *Service) DeviceByToken(ctx context.Context, token string) (Device, error) {
	d, err := scanDevice(s.Store.R.QueryRowContext(ctx, "SELECT "+deviceCols+" FROM kobo_devices d WHERE d.token = ?", token))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

func (s *Service) CreateDevice(ctx context.Context, name string) (Device, error) {
	if name == "" {
		name = "Kobo"
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return Device{}, err
	}
	res, err := s.Store.W.ExecContext(ctx, "INSERT INTO kobo_devices (token, name, created_at) VALUES (?, ?, ?)",
		hex.EncodeToString(b), name, time.Now().UTC())
	if err != nil {
		return Device{}, err
	}
	id, _ := res.LastInsertId()
	return s.Device(ctx, id)
}

// DeviceUpdate changes a device; nil fields stay. Every Kobo gets every
// book, so the name is all there is to change.
type DeviceUpdate struct {
	Name *string
}

func (s *Service) UpdateDevice(ctx context.Context, id int64, u DeviceUpdate) (Device, error) {
	if _, err := s.Device(ctx, id); err != nil {
		return Device{}, err
	}
	if u.Name != nil && *u.Name != "" {
		if _, err := s.Store.W.ExecContext(ctx, "UPDATE kobo_devices SET name = ? WHERE id = ?", *u.Name, id); err != nil {
			return Device{}, err
		}
	}
	return s.Device(ctx, id)
}

func (s *Service) DeleteDevice(ctx context.Context, id int64) error {
	res, err := s.Store.W.ExecContext(ctx, "DELETE FROM kobo_devices WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ResetDevice forgets what the device was sent and what is on the way, so its
// next sync sends every book again (with reading state), including books
// removed on it.
func (s *Service) ResetDevice(ctx context.Context, id int64) (Device, error) {
	if _, err := s.Device(ctx, id); err != nil {
		return Device{}, err
	}
	tx, err := s.Store.W.BeginTx(ctx, nil)
	if err != nil {
		return Device{}, err
	}
	defer tx.Rollback()
	for _, q := range []string{
		"DELETE FROM kobo_device_books WHERE device_id = ?",
		"DELETE FROM kobo_device_tags WHERE device_id = ?",
		"DELETE FROM kobo_device_covers WHERE device_id = ?",
		"DELETE FROM kobo_sync_pending WHERE device_id = ?",
		"UPDATE kobo_devices SET sync_confirmed = NULL WHERE id = ?",
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return Device{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Device{}, err
	}
	return s.Device(ctx, id)
}

func (s *Service) deviceLock(id int64) *sync.Mutex {
	m, _ := s.syncMu.LoadOrStore(id, &sync.Mutex{})
	return m.(*sync.Mutex)
}
