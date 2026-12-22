package kobo

// Highlights made in the web reader, on their way to the Kobo (off by default).
//
// A Kobo that syncs sends its own highlights, then asks Kobo's cloud which
// books changed (checkforchanges), then fetches those books' lists. Right
// before its question goes on to the cloud, the web highlights of the books it
// asks about are put there with the sign-in of that very request. The cloud
// then says the books changed, and the Kobo fetches them by itself. It is never
// handed a list made here: it deletes whatever a list lacks.
//
// The sign-in is used for that one request's work and never kept or logged.
//
// The cloud's list is fetched before anything is sent and again afterwards.
// The first shows what an earlier try got through (its answer may have been
// lost), and without it nothing is sent. The second shows what the cloud made
// of it. Should it lack a highlight it had before, that one is put back and
// the setting turns itself off.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"bookserver/internal/highlights"
)

const (
	settingWebHighlights = "kobo.webHighlights"        // off (default) | all | book:<id>
	settingWebStopped    = "kobo.webHighlightsStopped" // why the setting turned itself off
)

// Which web highlights go to the Kobo.
const (
	WebHighlightsOff  = "off"
	WebHighlightsBook = "book" // those of one book
	WebHighlightsAll  = "all"
)

// ErrBadWebHighlights refuses a choice that names no book of the library.
var ErrBadWebHighlights = errors.New("web highlights go to the Kobo for all books, one book of the library, or not at all")

// webSendTime is how long a syncing Kobo waits for the web highlights. What
// is left goes with its next sync.
const webSendTime = 10 * time.Second

func (s *Service) webSendTime() time.Duration {
	if s.WebSendTime > 0 {
		return s.WebSendTime
	}
	return webSendTime
}

func parseWebHighlights(v string) (mode string, bookID int64) {
	if v == WebHighlightsAll {
		return WebHighlightsAll, 0
	}
	if id, ok := strings.CutPrefix(v, "book:"); ok {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil && n > 0 {
			return WebHighlightsBook, n
		}
	}
	return WebHighlightsOff, 0
}

// setWebHighlights stores the choice. A new one gives highlights the cloud
// turned down another try.
func (s *Service) setWebHighlights(ctx context.Context, mode string, bookID int64) error {
	v := WebHighlightsOff
	switch mode {
	case WebHighlightsOff, "":
	case WebHighlightsAll:
		v = WebHighlightsAll
	case WebHighlightsBook:
		v = "book:" + strconv.FormatInt(bookID, 10)
	}
	old, err := s.setting(ctx, settingWebHighlights)
	if err != nil {
		return err
	}
	if old == v || old == "" && v == WebHighlightsOff {
		return nil
	}
	if err := s.putSetting(ctx, settingWebHighlights, v); err != nil {
		return err
	}
	if err := s.putSetting(ctx, settingWebStopped, ""); err != nil {
		return err
	}
	if s.Highlights == nil {
		return nil
	}
	return s.Highlights.RetryToKobo(ctx)
}

func (s *Service) checkWebHighlights(ctx context.Context, mode string, bookID int64) error {
	switch mode {
	case "", WebHighlightsOff, WebHighlightsAll:
		return nil
	case WebHighlightsBook:
		var found bool
		if err := s.Store.R.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM books WHERE id = ?)", bookID).Scan(&found); err != nil {
			return err
		}
		if found {
			return nil
		}
	}
	return ErrBadWebHighlights
}

// WebHighlightsStopped says why sending turned itself off; "" when it did not.
func (s *Service) WebHighlightsStopped(ctx context.Context) (string, error) {
	return s.setting(ctx, settingWebStopped)
}

// webBooks is the books a Kobo asks about that have web highlights to send.
func (s *Service) webBooks(ctx context.Context, check []byte) ([]bookRef, error) {
	st, err := s.Settings(ctx)
	if err != nil || !st.Highlights || st.WebHighlights == WebHighlightsOff {
		return nil, err
	}
	waiting, err := s.Highlights.WaitingForKobo(ctx)
	if err != nil || len(waiting) == 0 {
		return nil, err
	}
	asked := contentIDs(check)
	var out []bookRef
	for _, id := range waiting {
		if st.WebHighlights == WebHighlightsBook && id != st.WebHighlightsBook {
			continue
		}
		b := bookRef{bookID: id}
		if err := s.Store.R.QueryRowContext(ctx, "SELECT uuid FROM books WHERE id = ?", id).Scan(&b.uuid); err != nil {
			return nil, err
		}
		if slices.Contains(asked, b.uuid) { // the Kobo has the book
			out = append(out, b)
		}
	}
	return out, nil
}

// sendWebHighlights puts the web highlights of the books in check, the body
// of a checkforchanges, into Kobo's cloud. The Kobo waits for it, but nothing
// that goes wrong here keeps its own sync from going on.
func (c *call) sendWebHighlights(check []byte) {
	s := c.s
	books, err := s.webBooks(c.ctx(), check)
	if err != nil {
		slog.Warn("Could not look for web highlights to send to the Kobo", "code", "KOB-260", "err", err)
		return
	}
	if len(books) == 0 || !s.webSend.TryLock() {
		return // one sender at a time; the other one has them
	}
	defer s.webSend.Unlock()
	// A Kobo that hangs up must not leave a highlight sent but not noted.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.ctx()), s.webSendTime())
	defer cancel()
	cl := cloudCaller{s: s, base: s.readingServicesURL(ctx), header: http.Header{}}
	copyHeaders(cl.header, c.r.Header)
	for _, h := range []string{"Content-Type", "Content-Length", "Accept-Encoding", "If-Match", "If-None-Match"} {
		cl.header.Del(h) // about the Kobo's own request
	}
	tried := false
	for _, b := range books {
		did, stop, err := s.sendBook(ctx, cl, c.dev, b)
		if err != nil {
			slog.Warn("Could not send web highlights to the Kobo; the next sync tries again", "code", "KOB-265", "book", b.bookID, "err", err)
		}
		tried = tried || did
		if stop {
			break
		}
	}
	if tried && s.Changed != nil {
		s.Changed()
	}
}

// sendBook sends one book's web highlights. did: something was sent or turned
// down. stop: no use trying further books now.
func (s *Service) sendBook(ctx context.Context, cl cloudCaller, dev Device, b bookRef) (did, stop bool, err error) {
	notes := context.WithoutCancel(ctx) // what happened is noted even when the time is up
	if changes, err := s.Highlights.ToKobo(ctx, b.bookID); err != nil || len(changes) == 0 {
		return false, false, err
	}
	asked := s.askList(b.bookID)
	before, stop, err := cl.list(ctx, b)
	if err != nil || before == nil || !before.complete {
		return false, stop, err
	}
	_, current, err := s.keepList(notes, dev, b.bookID, before.annotations, true, asked)
	if err != nil || !current {
		return false, false, err // a Kobo is sending highlights of this book right now
	}
	if err := s.markCopied(notes, b.bookID, before.etag); err != nil {
		return false, false, err
	}
	// Asked again: the list may have shown that some of them are there.
	changes, err := s.Highlights.ToKobo(ctx, b.bookID)
	if err != nil {
		return false, false, err
	}
	var sent []highlights.KoboChange
	for _, ch := range changes {
		status, err := cl.patch(ctx, b, ch)
		switch {
		case err != nil:
			// It may have arrived all the same: the next list tells.
			slog.Warn("Kobo's cloud did not answer when sent a web highlight; the next sync tries again", "code", "KOB-261", "book", b.bookID, "err", err)
			stop = true
		case status/100 == 2:
			sent = append(sent, ch)
		case status/100 == 4 && status != http.StatusUnauthorized && status != http.StatusForbidden &&
			status != http.StatusRequestTimeout && status != http.StatusTooManyRequests:
			did = true
			slog.Warn("Kobo's cloud turned a web highlight down", "code", "KOB-262", "book", b.bookID, "status", status)
			if err := s.Highlights.Refused(notes, ch, fmt.Sprintf("Kobo's cloud turned it down (answer %d)", status)); err != nil {
				return did, true, err
			}
		default: // the sign-in, or the cloud is busy: nothing to do with this highlight
			slog.Warn("Kobo's cloud takes no web highlights now; the next sync tries again", "code", "KOB-266", "book", b.bookID, "status", status)
			stop = true
		}
		if stop {
			break
		}
	}
	if len(sent) == 0 {
		return did, stop, nil
	}
	off, err := s.checkSent(ctx, cl, b, before, sent, asked)
	return true, stop || off, err
}

// checkSent looks at the book's list again after sent went to the cloud. off:
// the cloud lost a highlight, and sending was turned off.
func (s *Service) checkSent(ctx context.Context, cl cloudCaller, b bookRef, before *cloudList, sent []highlights.KoboChange, asked listMark) (off bool, err error) {
	notes := context.WithoutCancel(ctx)
	after, _, err := cl.list(ctx, b)
	if err != nil || after == nil || !after.complete {
		// No list to compare with: go by the cloud's yes to each.
		for _, ch := range sent {
			if e := s.Highlights.InCloud(notes, ch); e != nil {
				return false, e
			}
		}
		return false, err
	}
	there := map[string]json.RawMessage{}
	for _, raw := range after.annotations {
		there[annotationID(raw)] = raw
	}
	removed := map[string]bool{}
	added, gone := 0, 0
	for _, ch := range sent {
		raw, has := there[ch.KoboID]
		if ch.Remove {
			removed[ch.KoboID] = true
		}
		if has == ch.Remove || has && !ch.SameNote(raw) {
			slog.Warn("Kobo's cloud said yes to a web highlight but its list does not show it", "code", "KOB-267", "book", b.bookID)
			if err := s.Highlights.Refused(notes, ch, "Kobo's cloud did not keep it"); err != nil {
				return false, err
			}
			continue
		}
		if err := s.Highlights.InCloud(notes, ch); err != nil {
			return false, err
		}
		if ch.Remove {
			gone++
		} else {
			added++
		}
	}
	if added+gone > 0 {
		slog.Info(fmt.Sprintf("Sent %d web highlight(s) to Kobo's cloud for the Kobo to fetch and removed %d.", added, gone), "code", "KOB-163", "book", b.bookID)
	}
	var lost []json.RawMessage
	for _, raw := range before.annotations {
		if id := annotationID(raw); id != "" && there[id] == nil && !removed[id] {
			lost = append(lost, raw)
		}
	}
	if len(lost) == 0 || s.askList(b.bookID) != asked {
		return false, nil // nothing missing, or a Kobo may have deleted it meanwhile
	}
	return true, s.stopWebHighlights(notes, cl, b, lost)
}

// stopWebHighlights puts highlights back that the cloud lost while web
// highlights went there, and turns the sending off.
func (s *Service) stopWebHighlights(ctx context.Context, cl cloudCaller, b bookRef, lost []json.RawMessage) error {
	why := fmt.Sprintf("Kobo's cloud lost %d other highlight(s) of a book while web highlights were sent. ", len(lost))
	ctx, cancel := context.WithTimeout(ctx, s.webSendTime())
	defer cancel()
	if status, err := cl.send(ctx, b, map[string]any{"updatedAnnotations": lost}); err == nil && status/100 == 2 {
		why += "They were put back there."
	} else {
		why += "They could not be put back there; BookServer still has them."
	}
	slog.Error("Sending web highlights to the Kobo turned itself off. "+why, "code", "KOB-263", "book", b.bookID)
	return errors.Join(s.putSetting(ctx, settingWebHighlights, WebHighlightsOff), s.putSetting(ctx, settingWebStopped, why))
}

func annotationID(raw json.RawMessage) string {
	var a struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &a)
	return a.ID
}

// noteOnKobo notes the web highlights in a list a Kobo just fetched.
func (s *Service) noteOnKobo(ctx context.Context, bookID int64, data []byte) error {
	page, err := parseAnnotationPage(data)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(page.annotations))
	for _, raw := range page.annotations {
		ids = append(ids, annotationID(raw))
	}
	return s.Highlights.OnKobo(ctx, bookID, ids)
}

// ---- asking the cloud with a Kobo's sign-in ----

// cloudCaller talks to Kobo's reading services as the Kobo whose request is
// being answered. header has its sign-in: never keep or log it.
type cloudCaller struct {
	s      *Service
	base   string
	header http.Header
}

// cloudList is a book's highlights in the cloud.
type cloudList struct {
	annotations []json.RawMessage
	etag        string
	complete    bool // false: there were too many pages to follow
}

func (cl cloudCaller) url(b bookRef) string {
	return cl.base + "/api/v3/content/" + b.uuid + "/annotations"
}

// patch sends one change.
func (cl cloudCaller) patch(ctx context.Context, b bookRef, ch highlights.KoboChange) (status int, err error) {
	if ch.Remove {
		return cl.send(ctx, b, map[string]any{"deletedAnnotationIds": []string{ch.KoboID}})
	}
	return cl.send(ctx, b, map[string]any{"updatedAnnotations": []json.RawMessage{ch.Raw}})
}

// send is the call a Kobo makes with its own changes. It never touches what
// the body does not name.
func (cl cloudCaller) send(ctx context.Context, b bookRef, body map[string]any) (status int, err error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, cl.url(b), bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header = cl.header.Clone()
	req.Header.Set("Content-Type", "application/json")
	resp, err := cl.s.client().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, nil
}
