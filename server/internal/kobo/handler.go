package kobo

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"bookserver/internal/covers"
	"bookserver/internal/store"
)

// Handler serves the Kobo protocol under prefix (Prefix): a device
// uses <prefix><token>/ as its api_endpoint.
func (s *Service) Handler(prefix string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, prefix)
		token, tail, _ := strings.Cut(rest, "/")
		dev, err := s.DeviceByToken(r.Context(), token)
		if err != nil {
			if !errors.Is(err, ErrNotFound) {
				slog.Error("Could not look up which Kobo is syncing", "code", "KOB-901", "err", err)
			}
			http.Error(w, "unknown Kobo sync link", http.StatusUnauthorized)
			return
		}
		if ua := r.UserAgent(); ua != "" && ua != dev.UserAgent {
			_, _ = s.Store.W.ExecContext(r.Context(), "UPDATE kobo_devices SET user_agent = ? WHERE id = ?", ua, dev.ID)
		}
		s.noteKoboID(r.Context(), dev, r)
		c := &call{s: s, w: w, r: r, dev: dev, tail: "/" + tail, base: s.baseURL(r, prefix+token)}
		st, err := s.Settings(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		c.proxy = st.ProxyStore
		c.highlights = st.Highlights
		slog.Debug(fmt.Sprintf("Kobo %q asked for %s %s.", dev.Name, r.Method, c.tail), "code", "KOB-100", "device", dev.ID)
		c.route()
	})
}

// baseURL is the address the device reaches us at, plus path. Every link a
// Kobo gets (downloads, covers, sync) starts with it.
//
// A real Kobo leaves the port out of its Host header ("Host: 192.0.2.3" for
// a server on :8200), so the host alone would send it to port 80. In order:
// PublicURL when set; what a proxy in front says; the Host header, with the
// port the connection arrived on when it names none.
func (s *Service) baseURL(r *http.Request, path string) string {
	if s.PublicURL != "" {
		return s.PublicURL + path
	}
	scheme, host := "http", r.Host
	proto, fwdHost := r.Header.Get("X-Forwarded-Proto"), r.Header.Get("X-Forwarded-Host")
	if r.TLS != nil || strings.EqualFold(proto, "https") {
		scheme = "https"
	}
	if fwdHost != "" {
		host = fwdHost
	}
	// Behind a proxy the Kobo talks to the proxy's port, not to ours.
	proxied := proto != "" || fwdHost != "" || r.Header.Get("X-Forwarded-For") != ""
	if !proxied && (&url.URL{Host: host}).Port() == "" {
		if port := localPort(r); port != "" && !(scheme == "http" && port == "80") && !(scheme == "https" && port == "443") {
			host += ":" + port
		}
	}
	return scheme + "://" + host + path
}

// localPort is the port this request's connection arrived on.
func localPort(r *http.Request) string {
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return ""
	}
	_, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return ""
	}
	return port
}

// ParsePublicURL checks a public address from the settings ("" = none) and
// drops a trailing slash.
func ParsePublicURL(v string) (string, error) {
	v = strings.TrimRight(strings.TrimSpace(v), "/")
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", fmt.Errorf("the public address %q must look like http://192.0.2.3:8200", v)
	}
	return v, nil
}

type call struct {
	s          *Service
	w          http.ResponseWriter
	r          *http.Request
	dev        Device
	tail       string // path after the token, with leading "/"
	base       string // http://host:port/kobo/<token>
	proxy      bool
	highlights bool // highlight sync on
}

func (c *call) ctx() context.Context { return c.r.Context() }

func (c *call) route() {
	parts := strings.Split(strings.Trim(c.tail, "/"), "/")
	m := c.r.Method
	switch {
	case c.tail == "/v1/initialization" && m == http.MethodGet:
		c.initialization()
	case strings.HasPrefix(c.tail, "/api/v3/content/"):
		c.annotations()
	case c.tail == "/v1/auth/device" && m == http.MethodPost:
		c.auth()
	case c.tail == "/v1/library/sync" && m == http.MethodGet:
		c.sync()
	case len(parts) == 3 && parts[0] == "download" && m == http.MethodGet:
		c.download(parts[1], parts[2])
	case strings.HasSuffix(c.tail, "/image.jpg") && (len(parts) == 5 || len(parts) == 6) && m == http.MethodGet:
		c.cover(parts)
	case len(parts) >= 3 && parts[0] == "v1" && parts[1] == "library" && parts[2] == "tags":
		c.tags(parts[3:])
	case len(parts) == 4 && parts[0] == "v1" && parts[1] == "library" && parts[3] == "metadata" && m == http.MethodGet:
		c.bookMetadata(parts[2])
	case len(parts) == 4 && parts[0] == "v1" && parts[1] == "library" && parts[3] == "state":
		c.state(parts[2])
	case len(parts) == 3 && parts[0] == "v1" && parts[1] == "library" && m == http.MethodDelete:
		c.archive(parts[2])
	default:
		c.forward()
	}
}

func (c *call) json(status int, v any) {
	c.w.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.w.WriteHeader(status)
	_ = json.NewEncoder(c.w).Encode(v)
}

func (c *call) fail(err error) {
	slog.Error(fmt.Sprintf("A request from Kobo %q failed (%s)", c.dev.Name, c.tail), "code", "KOB-900", "device", c.dev.ID, "err", err)
	http.Error(c.w, "internal error", http.StatusInternalServerError)
}

// book finds one of our books by its uuid (nil when it is not ours).
func (c *call) book(bookUUID string) (*store.BookMeta, error) {
	var id int64
	err := c.s.Store.R.QueryRowContext(c.ctx(), "SELECT id FROM books WHERE uuid = ?", bookUUID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	books, err := c.s.Store.LoadBookMeta(c.ctx(), []int64{id})
	if err != nil || len(books) == 0 {
		return nil, err
	}
	return books[0], nil
}

// forward hands a request we don't answer to the Kobo store, or answers it
// with an empty success when the proxy is off.
func (c *call) forward() {
	if c.proxy {
		c.passThrough(nil)
		return
	}
	c.json(http.StatusOK, obj{})
}

// ---- initialization and auth ----

func (c *call) initialization() {
	var res map[string]any
	// The store's resources (the store addresses the Kobo uses) are fetched
	// even with the proxy off, and kept for when the store can't be reached.
	if resp, body, err := c.toStore(nil); err == nil && resp.StatusCode == http.StatusOK {
		var doc struct {
			Resources map[string]any `json:"Resources"`
		}
		if json.Unmarshal(body, &doc) == nil && len(doc.Resources) > 0 {
			res = doc.Resources
			_ = c.s.putSetting(c.ctx(), settingResources, string(body))
		}
	} else if err != nil {
		slog.Warn("The Kobo store did not answer the start-up request; using the saved answer", "code", "KOB-210", "err", err)
	} else {
		slog.Warn(fmt.Sprintf("The Kobo store answered the start-up request with %s; using the saved answer.", resp.Status), "code", "KOB-211")
	}
	if res == nil {
		if cached, _ := c.s.setting(c.ctx(), settingResources); cached != "" {
			var doc struct {
				Resources map[string]any `json:"Resources"`
			}
			if json.Unmarshal([]byte(cached), &doc) == nil {
				res = doc.Resources
			}
		}
	}
	if res == nil {
		res = map[string]any{}
	}
	// Every store API address goes through us; covers and sync are ours.
	store := c.s.storeURL()
	for k, v := range res {
		if sv, ok := v.(string); ok && strings.HasPrefix(sv, store) {
			res[k] = c.base + strings.TrimPrefix(sv, store)
		}
	}
	if c.highlights {
		// Highlights come to us (annotations.go); remember Kobo's own address.
		if v, ok := res["reading_services_host"].(string); ok && strings.HasPrefix(v, "http") && !strings.Contains(v, Prefix) {
			_ = c.s.putSetting(c.ctx(), settingReadingServices, v)
		}
		res["reading_services_host"] = c.base
	}
	res["library_sync"] = c.base + "/v1/library/sync"
	res["image_host"] = c.base
	res["image_url_template"] = c.base + "/{ImageId}/{width}/{height}/false/image.jpg"
	res["image_url_quality_template"] = c.base + "/{ImageId}/{width}/{height}/{Quality}/{IsGreyscale}/image.jpg"
	c.w.Header().Set("x-kobo-apitoken", "e30=")
	c.json(http.StatusOK, obj{"Resources": res})
}

func (c *call) auth() {
	if c.proxy {
		resp, body, err := c.toStore(nil)
		if err == nil && resp.StatusCode < 500 {
			c.relay(resp, body)
			return
		}
		slog.Warn("The Kobo store did not answer the sign-in; BookServer answered it itself", "code", "KOB-220", "err", err)
	}
	var req struct {
		UserKey string `json:"UserKey"`
	}
	_ = json.NewDecoder(io.LimitReader(c.r.Body, 1<<16)).Decode(&req)
	c.json(http.StatusOK, obj{
		"AccessToken": randomToken(), "RefreshToken": randomToken(), "TokenType": "Bearer",
		"TrackingId": uuid.NewString(), "UserKey": req.UserKey,
	})
}

func randomToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

// ---- library sync ----

func (c *call) sync() {
	tok := parseToken(c.r.Header.Get("X-Kobo-SyncToken"))

	// The store's part first, with the store's own token.
	var storeEntries []json.RawMessage
	storeMore := false
	if c.proxy {
		h := http.Header{}
		if tok.Store != "" {
			h.Set("X-Kobo-SyncToken", tok.Store)
		}
		resp, body, err := c.toStore(h)
		switch {
		case err != nil:
			slog.Warn("Could not reach the Kobo store during sync; only BookServer books were sent", "code", "KOB-230", "err", err)
		case resp.StatusCode == http.StatusUnauthorized && c.r.Header.Get("Authorization") != "":
			// The Kobo's store sign-in expired: tell it, so it renews it
			// (through us) and syncs again. Nothing is recorded as sent, and
			// a token from the store must not replace ours on the Kobo.
			slog.Info(fmt.Sprintf("The Kobo store sign-in of %q expired; the Kobo renews it and syncs again.", c.dev.Name), "code", "KOB-130", "device", c.dev.ID)
			resp.Header.Del("X-Kobo-SyncToken")
			c.relay(resp, body)
			return
		case resp.StatusCode != http.StatusOK:
			slog.Warn(fmt.Sprintf("The Kobo store answered the sync with %s; only BookServer books were sent.", resp.Status), "code", "KOB-231")
		default:
			if json.Unmarshal(body, &storeEntries) != nil {
				storeEntries = nil
			}
			if t := resp.Header.Get("X-Kobo-SyncToken"); t != "" {
				tok.Store = t
			}
			storeMore = strings.EqualFold(resp.Header.Get("X-Kobo-Sync"), "continue")
		}
	}

	ours, receipt, more, err := c.s.librarySync(c.ctx(), c.dev, c.base, tok)
	if err != nil {
		c.fail(err)
		return
	}
	tok.Receipt = &receipt
	out := make([]any, 0, len(ours)+len(storeEntries))
	for _, e := range ours {
		out = append(out, e)
	}
	for _, e := range storeEntries {
		out = append(out, e)
	}
	c.w.Header().Set("X-Kobo-SyncToken", tok.String())
	if more || storeMore {
		c.w.Header().Set("X-Kobo-Sync", "continue")
	}
	if c.s.Changed != nil {
		c.s.Changed()
	}
	{
		msg := fmt.Sprintf("Kobo %q synced: %d book change(s) from BookServer, %d from the Kobo store.", c.dev.Name, len(ours), len(storeEntries))
		if more || storeMore {
			msg = strings.TrimSuffix(msg, ".") + "; more follow in the next round."
		}
		lvl := slog.LevelInfo
		if len(ours) == 0 && len(storeEntries) == 0 {
			lvl = slog.LevelDebug // nothing new: the Kobo checks often
		}
		slog.Log(c.ctx(), lvl, msg, "code", "KOB-110", "device", c.dev.ID)
	}
	c.json(http.StatusOK, out)
}

// ---- books ----

func (c *call) bookMetadata(bookUUID string) {
	b, err := c.book(bookUUID)
	if err != nil {
		c.fail(err)
		return
	}
	if b == nil {
		c.forward()
		return
	}
	covers, err := deviceCovers(c.ctx(), c.s.Store.R, c.dev.ID, b.UUID)
	if err != nil {
		c.fail(err)
		return
	}
	c.json(http.StatusOK, []obj{metadata(b, c.base, covers[b.UUID].id(b))})
}

func (c *call) download(bookUUID, format string) {
	b, err := c.book(bookUUID)
	if err != nil {
		c.fail(err)
		return
	}
	if b == nil {
		http.NotFound(c.w, c.r)
		return
	}
	f, ok := b.Files[format]
	if !ok {
		http.NotFound(c.w, c.r)
		return
	}
	fh, err := c.s.Store.OpenDownload(c.ctx(), c.s.Paths.Root, b.ID, format, f.Path)
	if errors.Is(err, os.ErrNotExist) {
		http.NotFound(c.w, c.r)
		return
	}
	if err != nil {
		c.fail(err)
		return
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		c.fail(err)
		return
	}
	name := filepath.Base(f.Path)
	if epub, ok := b.Files["epub"]; ok && format == "kepub" {
		// The alternating on-disk slot is not part of the download name.
		source := filepath.Base(epub.Path)
		name = strings.TrimSuffix(source, filepath.Ext(source)) + ".kepub.epub"
	}
	slog.Info(fmt.Sprintf("Kobo %q is downloading %q (%s, %d KB).", c.dev.Name, b.Title, format, st.Size()/1024),
		"code", "KOB-120", "device", c.dev.ID, "book", b.ID)
	c.w.Header().Set("Content-Type", "application/epub+zip")
	c.w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	http.ServeContent(c.w, c.r, name, st.ModTime(), fh)
}

// cover: /<uuid>/<w>/<h>/<grey>/image.jpg or /<uuid>/<w>/<h>/<quality>/<grey>/image.jpg
func (c *call) cover(parts []string) {
	bookUUID, _, _ := parseImageID(parts[0])
	b, err := c.book(bookUUID)
	if err != nil {
		c.fail(err)
		return
	}
	if b == nil || b.CoverVersion == 0 {
		if c.proxy && b == nil {
			// A store book: its covers come from Kobo's image server.
			http.Redirect(c.w, c.r, "https://cdn.kobo.com/book-images/"+strings.Join(parts, "/"), http.StatusTemporaryRedirect)
			return
		}
		http.NotFound(c.w, c.r)
		return
	}
	size := "full"
	width, _ := strconv.Atoi(parts[1])
	height, _ := strconv.Atoi(parts[2])
	if height > 0 && height <= largeCover {
		size = "thumb"
	}
	c.w.Header().Set("Content-Type", "image/jpeg")
	c.w.Header().Set("Cache-Control", "public, max-age=86400")
	w := &sentWriter{ResponseWriter: c.w, status: http.StatusOK}
	path := c.s.Paths.CoverPath(b.UUID, size)
	var smaller []byte
	if size == "full" {
		if smaller, err = covers.Fit(path, max(width, 0), max(height, 0), maxCoverBytes); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn(fmt.Sprintf("Could not make the cover of %q smaller for the Kobo; it gets the original", b.Title), "code", "KOB-244", "book", b.ID, "err", err)
		}
	}
	if smaller != nil {
		http.ServeContent(w, c.r, "", time.Time{}, bytes.NewReader(smaller))
	} else {
		http.ServeFile(w, c.r, path)
	}
	if size == "full" && w.whole() && c.ctx().Err() == nil {
		c.s.coverFetched(context.WithoutCancel(c.ctx()), c.dev.ID, b, parts[0])
	}
}

func (c *call) archive(bookUUID string) {
	b, err := c.book(bookUUID)
	if err != nil {
		c.fail(err)
		return
	}
	if b == nil {
		c.forward()
		return
	}
	// The book may still be on the way for us (the Kobo confirms it only at its
	// next sync): it is remembered as removed all the same.
	if _, err := c.s.Store.W.ExecContext(c.ctx(), `INSERT INTO kobo_device_books (device_id, book_uuid, version, archived, kobo_status, synced_at)
		VALUES (?1, ?2, '', 1,
			(SELECT kobo_status FROM kobo_sync_pending WHERE device_id = ?1 AND kind = 'book' AND item = ?2 AND op = 'put' ORDER BY receipt DESC LIMIT 1),
			COALESCE((SELECT sent_at FROM kobo_sync_pending WHERE device_id = ?1 AND kind = 'book' AND item = ?2 AND op = 'put' ORDER BY receipt DESC LIMIT 1), ?3))
		ON CONFLICT (device_id, book_uuid) DO UPDATE SET archived = 1`, c.dev.ID, b.UUID, time.Now().UTC()); err != nil {
		c.fail(err)
		return
	}
	slog.Info(fmt.Sprintf("%q was removed on Kobo %q; it stays in the library.", b.Title, c.dev.Name), "code", "KOB-140", "device", c.dev.ID, "book", b.ID)
	if c.s.Changed != nil {
		c.s.Changed()
	}
	c.w.WriteHeader(http.StatusNoContent)
}

// ---- reading state ----

func (c *call) state(bookUUID string) {
	b, err := c.book(bookUUID)
	if err != nil {
		c.fail(err)
		return
	}
	if b == nil {
		c.forward()
		return
	}
	switch c.r.Method {
	case http.MethodGet:
		r, err := c.s.currentReading(c.ctx(), c.dev, b)
		if err != nil {
			c.fail(err)
			return
		}
		c.json(http.StatusOK, []obj{readingStateJSON(b, r)})
	case http.MethodPut:
		var req struct {
			ReadingStates []readingUpdate `json:"ReadingStates"`
		}
		if err := json.NewDecoder(io.LimitReader(c.r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(c.w, "bad reading state", http.StatusBadRequest)
			return
		}
		results := []obj{}
		reading, stats := false, false
		for _, u := range req.ReadingStates {
			if u.EntitlementID != "" && u.EntitlementID != b.UUID {
				continue
			}
			res, err := c.s.applyReading(c.ctx(), c.dev, b, u)
			if err != nil {
				c.fail(err)
				return
			}
			reading = reading || res.changed()
			stats = stats || res.stats
			ok := obj{"Result": "Success"}
			results = append(results, obj{"EntitlementId": b.UUID, "CurrentBookmarkResult": ok, "StatisticsResult": ok, "StatusInfoResult": ok})
		}
		// New reading time alone refreshes the pages that show it, but is
		// nothing Hardcover needs to hear about.
		if (reading || stats) && c.s.Library != nil {
			c.s.Library("reading", []int64{b.ID})
		}
		if reading && c.s.ReadingChanged != nil {
			c.s.ReadingChanged(context.WithoutCancel(c.ctx()), []int64{b.ID})
		}
		c.json(http.StatusOK, obj{"RequestResult": "Success", "UpdateResults": results})
	default:
		c.forward()
	}
}

// ---- collections ----

// tags: the Kobo creating or changing collections. Our shelves' collections
// are one way (changes on the Kobo are accepted and ignored); the Kobo's
// own collections belong to the store.
func (c *call) tags(rest []string) {
	if len(rest) > 0 && c.s.isOurTag(c.ctx(), c.dev.ID, rest[0]) {
		c.w.WriteHeader(http.StatusOK)
		return
	}
	if c.proxy {
		c.passThrough(nil)
		return
	}
	if len(rest) == 0 && c.r.Method == http.MethodPost {
		c.json(http.StatusCreated, uuid.NewString())
		return
	}
	c.w.WriteHeader(http.StatusOK)
}

// ---- store proxy ----

// hopHeaders are not passed through a proxy.
var hopHeaders = map[string]bool{
	"Connection": true, "Keep-Alive": true, "Proxy-Authenticate": true, "Proxy-Authorization": true,
	"Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true, "Host": true,
	"Accept-Encoding": true, "Content-Length": true, "X-Forwarded-For": true, "X-Forwarded-Host": true,
	"X-Forwarded-Proto": true,
}

// toStore sends this request (same method, path, query, headers and body)
// to the Kobo store, with extra headers set, and reads the whole answer.
func (c *call) toStore(extra http.Header) (*http.Response, []byte, error) {
	var body []byte
	if c.r.Body != nil {
		var err error
		if body, err = io.ReadAll(io.LimitReader(c.r.Body, 16<<20)); err != nil {
			return nil, nil, err
		}
		c.r.Body = io.NopCloser(bytes.NewReader(body)) // still readable afterwards
	}
	u := c.s.storeURL() + c.tail
	if c.r.URL.RawQuery != "" {
		u += "?" + c.r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(c.ctx(), c.r.Method, u, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	for k, vs := range c.r.Header {
		if hopHeaders[http.CanonicalHeaderKey(k)] {
			continue
		}
		req.Header[k] = vs
	}
	if extra != nil {
		req.Header.Del("X-Kobo-SyncToken")
		for k, vs := range extra {
			req.Header[k] = vs
		}
	}
	resp, err := c.s.client().Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, nil, err
	}
	return resp, data, nil
}

// passThrough proxies the request to the store and the answer back.
func (c *call) passThrough(extra http.Header) {
	resp, body, err := c.toStore(extra)
	if err != nil {
		slog.Warn(fmt.Sprintf("Could not reach the Kobo store for %s", c.tail), "code", "KOB-240", "err", err)
		http.Error(c.w, "Kobo store unreachable", http.StatusBadGateway)
		return
	}
	c.relay(resp, body)
}

func (c *call) relay(resp *http.Response, body []byte) {
	for k, vs := range resp.Header {
		if hopHeaders[http.CanonicalHeaderKey(k)] || strings.EqualFold(k, "Content-Encoding") {
			continue
		}
		c.w.Header()[k] = vs
	}
	// Redirects to store addresses stay with us.
	if loc := resp.Header.Get("Location"); strings.HasPrefix(loc, c.s.storeURL()) {
		c.w.Header().Set("Location", c.base+strings.TrimPrefix(loc, c.s.storeURL()))
	}
	c.w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	c.w.WriteHeader(resp.StatusCode)
	_, _ = c.w.Write(body)
}
