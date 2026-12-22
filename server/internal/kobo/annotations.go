package kobo

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"bookserver/internal/highlights"
)

// Highlights, notes and bookmarks (feat/highlights).
//
// A Kobo syncs annotations with its "reading services" (the start-up
// resource reading_services_host, normally https://readingservices.kobo.com):
//
//	POST  /api/v3/content/checkforchanges      [{ContentId, etag}] -> which books changed
//	GET   /api/v3/content/<book>/annotations    {"annotations": [...], "nextPageOffsetToken"}
//	PATCH /api/v3/content/<book>/annotations    {"updatedAnnotations": [...], "deletedAnnotationIds": [...]}
//
// When highlight sync is on, start-up points reading_services_host at this
// server, and:
//
//   - With the store proxy on and a signed-in Kobo ("cloud" mode), every call
//     goes on to Kobo's reading services unchanged, as before, and the
//     server keeps a copy of what passes: uploads (PATCH) and full downloads
//     (GET). Kobo's cloud stays what the Kobo syncs against, so the Kobo
//     never loses a highlight because of us. Existing highlights of our
//     books are fetched from the cloud once (backfill). Highlights made in
//     the web reader can be sent there too (web_highlights.go).
//   - Without (no Kobo account, "local" mode), the server keeps the uploads
//     and answers checkforchanges with "nothing changed" and downloads with
//     401: the Kobo treats a download as the complete set for a book and
//     deletes what is missing, so it is never sent one. Web highlights stay
//     here then.
//
// The Kobo may drop the path of reading_services_host and call
// /api/v3/content/... at the server's root, without its sync token; it is
// then known by its x-kobo-deviceid header (RootHandler).

// ReadingServicesURL is Kobo's annotation service.
const ReadingServicesURL = "https://readingservices.kobo.com"

const (
	settingHighlights      = "kobo.highlights"       // "0" turns highlight sync off
	settingReadingServices = "kobo.reading_services" // the store's reading_services_host
)

// Annotations is what the Kobo protocol needs from the highlights service.
type Annotations interface {
	FromKobo(ctx context.Context, deviceID, bookID int64, raws []json.RawMessage) (int, error)
	ReplaceFromKobo(ctx context.Context, deviceID, bookID int64, raws []json.RawMessage) (int, error)
	PartFromKobo(ctx context.Context, deviceID, bookID int64, raws []json.RawMessage) (int, error)
	MergeFromKobo(ctx context.Context, deviceID, bookID int64, raws []json.RawMessage) (int, error)
	Expect(ctx context.Context, bookID int64, upload string, updated []json.RawMessage, deleted []string) error
	Arrived(ctx context.Context, upload string) error
	DeletedOnKobo(ctx context.Context, bookID int64, koboIDs []string) (int, error)

	// Web highlights for the Kobo (web_highlights.go).
	WaitingForKobo(ctx context.Context) ([]int64, error)
	ToKobo(ctx context.Context, bookID int64) ([]highlights.KoboChange, error)
	InCloud(ctx context.Context, c highlights.KoboChange) error
	Refused(ctx context.Context, c highlights.KoboChange, why string) error
	OnKobo(ctx context.Context, bookID int64, koboIDs []string) error
	RetryToKobo(ctx context.Context) error
}

// RootHandler serves /api/v3/content/ for Kobos that call reading services
// at the server root.
func (s *Service) RootHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dev, _ := s.deviceByKoboID(r.Context(), r.Header.Get("x-kobo-deviceid"))
		st, err := s.Settings(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		c := &call{s: s, w: w, r: r, dev: dev, tail: r.URL.Path, base: s.baseURL(r, ""), proxy: st.ProxyStore}
		c.annotations()
	})
}

// deviceByKoboID finds the device with that Kobo device id; with only one
// device, that one. ID 0 when unknown.
func (s *Service) deviceByKoboID(ctx context.Context, koboID string) (Device, error) {
	if koboID != "" {
		d, err := scanDevice(s.Store.R.QueryRowContext(ctx, "SELECT "+deviceCols+" FROM kobo_devices d WHERE d.kobo_device_id = ?", koboID))
		if err == nil {
			return d, nil
		}
	}
	devs, err := s.Devices(ctx)
	if err == nil && len(devs) == 1 {
		return devs[0], nil
	}
	return Device{Name: "unknown Kobo"}, err
}

// noteKoboID remembers the device's own id (from a call with its token).
func (s *Service) noteKoboID(ctx context.Context, dev Device, r *http.Request) {
	if id := r.Header.Get("x-kobo-deviceid"); id != "" && id != dev.KoboDeviceID {
		_, _ = s.Store.W.ExecContext(ctx, "UPDATE kobo_devices SET kobo_device_id = ? WHERE id = ?", id, dev.ID)
	}
}

func (s *Service) readingServicesURL(ctx context.Context) string {
	if v, _ := s.setting(ctx, settingReadingServices); strings.HasPrefix(v, "http") && !strings.Contains(v, Prefix) {
		return strings.TrimRight(v, "/")
	}
	return ReadingServicesURL
}

// cloud: annotation calls go on to Kobo's reading services.
func (c *call) cloud() bool {
	return c.proxy && c.r.Header.Get("Authorization") != ""
}

func (c *call) annotations() {
	tail := c.tail
	if i := strings.Index(tail, "/api/v3/content/"); i >= 0 {
		tail = tail[i+len("/api/v3/content/"):]
	}
	parts := strings.Split(strings.Trim(tail, "/"), "/")
	m := c.r.Method
	switch {
	case len(parts) == 1 && parts[0] == "checkforchanges" && m == http.MethodPost:
		c.checkForChanges()
	case len(parts) == 2 && parts[1] == "annotations" && m == http.MethodGet:
		c.getAnnotations(parts[0])
	case len(parts) == 2 && parts[1] == "annotations" && m == http.MethodPatch:
		c.patchAnnotations(parts[0])
	default:
		if c.cloud() {
			c.toReadingServices(nil)
			return
		}
		http.NotFound(c.w, c.r)
	}
}

// toReadingServices passes the call on to Kobo's reading services and
// relays the answer; it returns the answer (nil on failure).
func (c *call) toReadingServices(body []byte) (*http.Response, []byte) {
	if body == nil && c.r.Body != nil {
		body, _ = io.ReadAll(io.LimitReader(c.r.Body, 16<<20))
	}
	path := c.r.URL.Path
	if i := strings.Index(path, "/api/v3/"); i >= 0 {
		path = path[i:]
	}
	u := c.s.readingServicesURL(c.ctx()) + path
	if c.r.URL.RawQuery != "" {
		u += "?" + c.r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(c.ctx(), c.r.Method, u, bytes.NewReader(body))
	if err != nil {
		c.fail(err)
		return nil, nil
	}
	copyHeaders(req.Header, c.r.Header)
	resp, err := c.s.client().Do(req)
	if err != nil {
		slog.Warn("Could not reach Kobo's highlight service; the Kobo tries again on its next sync", "code", "KOB-250", "err", err)
		http.Error(c.w, "Kobo reading services unreachable", http.StatusBadGateway)
		return nil, nil
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		http.Error(c.w, "Kobo reading services answer cut off", http.StatusBadGateway)
		return nil, nil
	}
	c.relay(resp, data)
	return resp, data
}

func copyHeaders(dst, src http.Header) {
	for k, vs := range src {
		if hopHeaders[http.CanonicalHeaderKey(k)] {
			continue
		}
		dst[k] = vs
	}
}

func (c *call) checkForChanges() {
	body, _ := io.ReadAll(io.LimitReader(c.r.Body, 4<<20))
	if c.cloud() {
		if c.s.Highlights != nil {
			c.sendWebHighlights(body) // first, so that the answer already names their books
		}
		resp, _ := c.toReadingServices(body)
		if resp != nil && resp.StatusCode < 300 && c.s.Highlights != nil {
			c.backfill(body)
		}
		return
	}
	// Local: nothing here is new to the Kobo (web highlights go through the cloud only).
	c.json(http.StatusOK, []string{})
}

// contentIDs reads checkforchanges' list: [{"ContentId", "etag"}] or ids.
func contentIDs(body []byte) []string {
	var objs []struct {
		ContentID string `json:"ContentId"`
	}
	var ids []string
	if json.Unmarshal(body, &objs) == nil {
		for _, o := range objs {
			if o.ContentID != "" {
				ids = append(ids, o.ContentID)
			}
		}
		if len(ids) > 0 {
			return ids
		}
	}
	_ = json.Unmarshal(body, &ids)
	return ids
}

// backfillBatch is how many books one checkforchanges copies from the cloud.
const backfillBatch = 25

// backfill copies the existing highlights of our books from Kobo's cloud,
// once per book, in the background, with the Kobo's own sign-in.
func (c *call) backfill(body []byte) {
	var todo []bookRef
	for _, id := range contentIDs(body) {
		if len(todo) >= backfillBatch {
			break
		}
		var bookID int64
		err := c.s.Store.R.QueryRowContext(c.ctx(), `SELECT b.id FROM books b WHERE b.uuid = ?
			AND NOT EXISTS (SELECT 1 FROM annotation_books ab WHERE ab.book_id = b.id)`, id).Scan(&bookID)
		if err == nil {
			todo = append(todo, bookRef{id, bookID})
		}
	}
	if len(todo) == 0 {
		return
	}
	h := http.Header{}
	copyHeaders(h, c.r.Header)
	h.Del("Content-Type")
	base := c.s.readingServicesURL(c.ctx())
	dev := c.dev
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		got := 0
		for _, b := range todo {
			n, stop, err := c.s.backfillBook(ctx, h, base, dev, b)
			if err != nil {
				slog.Warn("Could not keep highlights fetched from Kobo's cloud", "code", "KOB-253", "book", b.bookID, "err", err)
			}
			got += n
			if stop {
				break
			}
		}
		if got > 0 {
			slog.Info(fmt.Sprintf("Copied %d existing highlight(s) from Kobo's cloud.", got), "code", "KOB-160", "device", dev.ID)
		}
	}()
}

// backfillMaxPages bounds how many pages of one book's highlights the
// background copy follows.
const backfillMaxPages = 200

// backfillBook copies one book's highlights from Kobo's cloud, following
// every page; only the whole set replaces what the book has here, and only
// then is the book marked as copied (BS-23). stop: no use trying further
// books now (cloud unreachable or the sign-in refused).
func (s *Service) backfillBook(ctx context.Context, h http.Header, base string, dev Device, b bookRef) (n int, stop bool, err error) {
	asked := s.askList(b.bookID)
	l, stop, err := cloudCaller{s: s, base: base, header: h}.list(ctx, b)
	if err != nil || l == nil {
		return 0, stop, err
	}
	// Endless paging: keep what came, but leave the book unmarked so that
	// nothing is taken as the complete set.
	n, current, err := s.keepList(ctx, dev, b.bookID, l.annotations, l.complete, asked)
	if err != nil || !current || !l.complete {
		return n, false, err // not marked: a later sync copies the book again
	}
	return n, false, s.markCopied(ctx, b.bookID, l.etag)
}

// list fetches all pages of a book's highlights; nil when the cloud gave none
// (logged). stop: no use asking for other books now.
func (cl cloudCaller) list(ctx context.Context, b bookRef) (l *cloudList, stop bool, err error) {
	l = &cloudList{}
	token := ""
	for page := 0; page < backfillMaxPages; page++ {
		u := cl.url(b) + "?limit=1000"
		if token != "" {
			u += "&pageOffsetToken=" + url.QueryEscape(token)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, true, err
		}
		req.Header = cl.header.Clone()
		resp, err := cl.s.client().Do(req)
		if err != nil {
			slog.Warn("Could not fetch existing highlights from Kobo's cloud", "code", "KOB-251", "err", err)
			return nil, true, nil
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			slog.Debug(fmt.Sprintf("Kobo's cloud answered %s for the highlights of a book.", resp.Status), "code", "KOB-252", "book", b.bookID)
			return nil, resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden, nil
		}
		if rerr != nil {
			return nil, false, rerr
		}
		doc, err := parseAnnotationPage(data)
		if err != nil {
			return nil, false, err
		}
		if page == 0 {
			l.etag = resp.Header.Get("ETag")
		}
		l.annotations = append(l.annotations, doc.annotations...)
		if doc.next == "" {
			l.complete = true
			return l, false, nil
		}
		token = doc.next
	}
	return l, false, nil
}

type bookRef struct {
	uuid   string
	bookID int64
}

// annotationPage is one reading-services GET answer.
type annotationPage struct {
	annotations []json.RawMessage
	next        string // nextPageOffsetToken; "" on the last page
}

// errNoAnnotationList: the answer has no "annotations" array ({} or null).
// It says nothing about the book's highlights, so it must never be taken
// as an empty set (BS-19).
var errNoAnnotationList = errors.New("the answer has no annotations list")

func parseAnnotationPage(data []byte) (annotationPage, error) {
	var doc struct {
		Annotations         *[]json.RawMessage `json:"annotations"`
		NextPageOffsetToken *string            `json:"nextPageOffsetToken"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return annotationPage{}, err
	}
	if doc.Annotations == nil {
		return annotationPage{}, errNoAnnotationList
	}
	p := annotationPage{annotations: *doc.Annotations}
	if doc.NextPageOffsetToken != nil {
		p.next = *doc.NextPageOffsetToken
	}
	return p, nil
}

// storeDownload keeps a book's annotations from a reading-services GET
// answer the Kobo asked for. Only a complete answer (the first page, with no
// further pages) replaces the book's set; any other page only adds. The book
// counts as copied once the last page went through. asked is from before the
// request; if an upload overtook the answer, or any page before it, the book
// is copied again later. token is the page asked for, "" for the first.
func (s *Service) storeDownload(ctx context.Context, dev Device, bookID int64, data []byte, etag, token string, asked listMark) (int, error) {
	doc, err := parseAnnotationPage(data)
	if err != nil {
		return 0, err
	}
	if token != "" {
		first, ok := s.firstPage(bookID, dev.ID, token)
		if !ok {
			// The pages before it are not known: no word on the whole list.
			return s.Highlights.MergeFromKobo(ctx, dev.ID, bookID, doc.annotations)
		}
		asked = first
	}
	n, current, err := s.keepList(ctx, dev, bookID, doc.annotations, token == "" && doc.next == "", asked)
	if err == nil {
		s.expectPage(bookID, dev.ID, doc.next, asked)
	}
	if err == nil && !current {
		_, err = s.Store.W.ExecContext(ctx, "DELETE FROM annotation_books WHERE book_id = ?", bookID)
		return n, err
	}
	if err != nil || doc.next != "" {
		return n, err
	}
	return n, s.markCopied(ctx, bookID, etag)
}

// markCopied notes that the book's highlights were copied from Kobo's cloud.
func (s *Service) markCopied(ctx context.Context, bookID int64, etag string) error {
	_, err := s.Store.W.ExecContext(ctx, `INSERT INTO annotation_books (book_id, kobo_etag, fetched_at) VALUES (?, ?, ?)
		ON CONFLICT (book_id) DO UPDATE SET kobo_etag = excluded.kobo_etag, fetched_at = excluded.fetched_at`, bookID, etag, time.Now().UTC())
	return err
}

func (c *call) bookID(bookUUID string) (int64, error) {
	var id int64
	err := c.s.Store.R.QueryRowContext(c.ctx(), "SELECT id FROM books WHERE uuid = ?", bookUUID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func (c *call) getAnnotations(bookUUID string) {
	if !c.cloud() {
		// Never hand a Kobo a set it could take as complete (see above).
		http.Error(c.w, "highlights are not served to the Kobo", http.StatusUnauthorized)
		return
	}
	id, err := c.bookID(bookUUID)
	asked := c.s.askList(id)
	resp, data := c.toReadingServices(nil)
	if resp == nil || resp.StatusCode != http.StatusOK || c.s.Highlights == nil || err != nil || id == 0 {
		return
	}
	token := c.r.URL.Query().Get("pageOffsetToken")
	n, err := c.s.storeDownload(context.WithoutCancel(c.ctx()), c.dev, id, data, resp.Header.Get("ETag"), token, asked)
	if err != nil {
		slog.Warn("Could not keep the highlights a Kobo downloaded", "code", "KOB-254", "book", id, "err", err)
	} else if n > 0 {
		slog.Info(fmt.Sprintf("Kobo %q: %d highlight change(s) copied from Kobo's cloud.", c.dev.Name, n), "code", "KOB-161", "device", c.dev.ID, "book", id)
	}
	// After the copy: that is what notes that the cloud has them.
	if err := c.s.noteOnKobo(context.WithoutCancel(c.ctx()), id, data); err != nil {
		slog.Warn("Could not note which web highlights a Kobo has", "code", "KOB-264", "book", id, "err", err)
	}
}

func (c *call) patchAnnotations(bookUUID string) {
	body, err := io.ReadAll(io.LimitReader(c.r.Body, 16<<20))
	if err != nil {
		http.Error(c.w, "bad request", http.StatusBadRequest)
		return
	}
	var req struct {
		Updated []json.RawMessage `json:"updatedAnnotations"`
		Deleted []string          `json:"deletedAnnotationIds"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(c.w, "bad annotations", http.StatusBadRequest)
		return
	}
	arrived := func() {}
	if c.s.Highlights != nil {
		id, err := c.bookID(bookUUID)
		if err != nil {
			c.fail(err)
			return
		}
		if id > 0 {
			defer c.s.beginUpload(id)() // until Kobo's cloud has it too
			ctx := context.WithoutCancel(c.ctx())
			if c.cloud() {
				upload := uuid.NewString()
				if err := c.s.Highlights.Expect(ctx, id, upload, req.Updated, req.Deleted); err != nil {
					c.fail(err)
					return
				}
				arrived = func() {
					if err := c.s.Highlights.Arrived(ctx, upload); err != nil {
						slog.Warn("Could not note that Kobo's cloud has the highlights a Kobo sent", "code", "KOB-255", "book", id, "err", err)
					}
				}
			}
			n, err := c.s.Highlights.FromKobo(ctx, c.dev.ID, id, req.Updated)
			if err != nil {
				c.fail(err)
				return
			}
			d, err := c.s.Highlights.DeletedOnKobo(ctx, id, req.Deleted)
			if err != nil {
				c.fail(err)
				return
			}
			if n+d > 0 {
				slog.Info(fmt.Sprintf("Kobo %q sent %d new or changed highlight(s) and deleted %d.", c.dev.Name, n, d),
					"code", "KOB-162", "device", c.dev.ID, "book", id)
			}
		}
	}
	if c.cloud() {
		if resp, _ := c.toReadingServices(body); resp != nil && resp.StatusCode/100 == 2 {
			arrived()
		}
		return
	}
	c.w.WriteHeader(http.StatusNoContent)
}
