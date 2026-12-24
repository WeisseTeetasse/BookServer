// Package kobosim is a pretend Kobo e-reader. It talks to BookServer's Kobo
// sync the way a real Kobo does (start-up, sign-in, paged library sync,
// downloads, covers, reading progress, removing books) and keeps a small
// "device" of its own, so the sync can be tested and watched without a
// real Kobo.
package kobosim

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// What the pretend Kobo says it is. Firmware 4.38 headers.
const (
	AppVersion  = "4.38.23852"
	DeviceModel = "Kobo Clara BW"
	PlatformID  = "00000000-0000-0000-0000-000000000390"
	userAgent   = "Mozilla/5.0 (Linux; U; Android 2.0; en-us;) AppleWebKit/538.1 (KHTML, like Gecko) Version/4.0 Mobile Safari/538.1 (Kobo Touch 0390/" + AppVersion + ")"
)

// Book is a book on the pretend device.
type Book struct {
	N           int       `json:"n"` // the number commands use
	UUID        string    `json:"uuid"`
	Title       string    `json:"title"`
	Authors     []string  `json:"authors"`
	Series      string    `json:"series,omitempty"`
	SeriesNum   string    `json:"seriesNum,omitempty"`
	Store       bool      `json:"store,omitempty"` // a Kobo store book (not from BookServer)
	DownloadURL string    `json:"downloadUrl,omitempty"`
	Format      string    `json:"format,omitempty"`
	Size        int64     `json:"size,omitempty"` // size the server announced
	FileSize    int64     `json:"fileSize"`       // size we got; 0 = not downloaded
	NeedsFile   bool      `json:"needsFile,omitempty"`
	ImageID     string    `json:"imageId,omitempty"` // the cover's id from BookServer
	CoverID     string    `json:"coverId,omitempty"` // the id the kept large cover was fetched under
	CoverOK     bool      `json:"coverOk"`
	Status      string    `json:"status"` // ReadyToRead | Reading | Finished
	Progress    float64   `json:"progress"`
	Place       string    `json:"place,omitempty"`    // where the book opens, "file#span"; "" = at its start
	Modified    time.Time `json:"modified,omitempty"` // of the reading state it has, its own or BookServer's
	Offer       *Offer    `json:"offer,omitempty"`    // asked when it was opened, not answered yet
	Minutes     int64     `json:"minutes"`
	Added       time.Time `json:"added"`
	Opened      time.Time `json:"opened,omitempty"`
}

// Tag is a collection on the pretend device.
type Tag struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Items []string `json:"items"` // book uuids
}

// State is everything the pretend device remembers (saved to state.json).
type State struct {
	Server      string           `json:"server"` // BookServer address
	Token       string           `json:"token"`  // the device's sync link token
	DeviceID    string           `json:"deviceId"`
	UserKey     string           `json:"userKey"`
	AccessToken string           `json:"accessToken,omitempty"`
	SyncToken   string           `json:"syncToken,omitempty"`
	NextN       int              `json:"nextN"`
	Books       map[string]*Book `json:"books"`
	Tags        map[string]*Tag  `json:"tags"`
	Open        string           `json:"open,omitempty"` // the open book
	LastSync    time.Time        `json:"lastSync,omitempty"`
	Resources   map[string]any   `json:"resources,omitempty"`
	// NoStore: the Kobo store refused this pretend device's sign-in during
	// a sync, so it syncs without one (BookServer books only).
	NoStore bool `json:"noStore,omitempty"`

	// Highlights, notes and bookmarks (annotations.go).
	Annotations        map[string]*Annotation `json:"annotations,omitempty"`
	DeletedAnnotations map[string][]string    `json:"deletedAnnotations,omitempty"` // book uuid -> ids, not sent yet
	AnnotationETags    map[string]string      `json:"annotationETags,omitempty"`
}

// Device is the pretend Kobo.
type Device struct {
	Name string // device name on BookServer
	Dir  string // where state and books are kept
	Log  *Log
	HTTP *http.Client

	// LoseCovers: cover requests never get out (Wi-Fi dropped), for tests.
	LoseCovers bool

	// Progress, while a sync runs (nil otherwise): shown on the screen.
	OnProgress func(text string)

	mu        sync.Mutex
	st        State
	authTried bool // sign-in already tried since start (no token came back)
}

func NewDevice(name, dir, server string, log *Log) (*Device, error) {
	d := &Device{Name: name, Dir: dir, Log: log, HTTP: &http.Client{Timeout: 2 * time.Minute}}
	if err := os.MkdirAll(filepath.Join(dir, "books"), 0o755); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(d.statePath())
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &d.st); err != nil {
			return nil, fmt.Errorf("reading %s: %w", d.statePath(), err)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, err
	}
	d.fresh()
	if server != "" && d.st.Server != strings.TrimRight(server, "/") {
		d.st.Server = strings.TrimRight(server, "/")
		d.st.Token = "" // another server: get a sync link there
	}
	return d, d.save()
}

func (d *Device) fresh() {
	if d.st.DeviceID == "" {
		d.st.DeviceID = strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	if d.st.UserKey == "" {
		d.st.UserKey = uuid.NewString()
	}
	if d.st.Books == nil {
		d.st.Books = map[string]*Book{}
	}
	if d.st.Tags == nil {
		d.st.Tags = map[string]*Tag{}
	}
	if d.st.NextN == 0 {
		d.st.NextN = 1
	}
}

func (d *Device) statePath() string { return filepath.Join(d.Dir, "state.json") }

func (d *Device) save() error {
	data, err := json.MarshalIndent(d.st, "", "  ")
	if err != nil {
		return err
	}
	tmp := d.statePath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, d.statePath())
}

// Snapshot is a copy of the state, safe to read.
func (d *Device) Snapshot() State {
	d.mu.Lock()
	defer d.mu.Unlock()
	data, _ := json.Marshal(d.st)
	var s State
	_ = json.Unmarshal(data, &s)
	return s
}

// Books in number order.
func (s State) Sorted() []*Book {
	out := make([]*Book, 0, len(s.Books))
	for _, b := range s.Books {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].N < out[j].N })
	return out
}

func (s State) ByN(n int) *Book {
	for _, b := range s.Books {
		if b.N == n {
			return b
		}
	}
	return nil
}

func (s State) SortedTags() []*Tag {
	out := make([]*Tag, 0, len(s.Tags))
	for _, t := range s.Tags {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func (d *Device) base() string { return d.st.Server + "/kobo-sync/" + d.st.Token }

// ---- HTTP ----

func (d *Device) request(method, u string, body any) (*http.Response, []byte, error) {
	return d.requestH(method, u, body, nil)
}

func (d *Device) requestH(method, u string, body any, extra map[string]string) (*http.Response, []byte, error) {
	var rd io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, u, rd)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	if strings.HasPrefix(u, d.st.Server+"/kobo-sync/") || strings.HasPrefix(u, d.st.Server+"/api/v3/content/") {
		req.Host = req.URL.Hostname() // a real Kobo leaves the port out
		req.Header.Set("x-kobo-deviceid", d.st.DeviceID)
		req.Header.Set("x-kobo-devicemodel", DeviceModel)
		req.Header.Set("x-kobo-appversion", AppVersion)
		req.Header.Set("x-kobo-platformid", PlatformID)
		req.Header.Set("x-kobo-deviceos", "3.0.35+")
		req.Header.Set("x-kobo-deviceosversion", "NA")
		req.Header.Set("x-kobo-affiliatename", "Kobo")
		req.Header.Set("x-kobo-userkey", d.st.UserKey)
		if d.st.AccessToken != "" {
			req.Header.Set("Authorization", "Bearer "+d.st.AccessToken)
		}
	}
	for k, v := range extra {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := d.HTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 512<<20))
	return resp, data, err
}

// ---- getting a sync link ----

// Link makes sure the device has a sync link on BookServer: it uses the
// BookServer device with the simulator's name, or adds one.
func (d *Device) Link() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.st.Token != "" {
		return nil
	}
	if d.st.Server == "" {
		return errors.New("no BookServer address set")
	}
	_, body, err := d.request(http.MethodGet, d.st.Server+"/api/kobo", nil)
	if err != nil {
		return fmt.Errorf("could not reach BookServer at %s: %w", d.st.Server, err)
	}
	var status struct {
		Devices []struct {
			Name         string   `json:"name"`
			ApiEndpoints []string `json:"apiEndpoints"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(body, &status); err != nil {
		return fmt.Errorf("BookServer's Kobo status was not JSON: %w", err)
	}
	var endpoints []string
	for _, dev := range status.Devices {
		if dev.Name == d.Name {
			endpoints = dev.ApiEndpoints
			d.Log.Infof("Using the Kobo %q that already exists on BookServer.", d.Name)
			break
		}
	}
	if endpoints == nil {
		resp, body, err := d.request(http.MethodPost, d.st.Server+"/api/kobo/devices", map[string]string{"name": d.Name})
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
			return fmt.Errorf("BookServer refused to add the Kobo: %s", resp.Status)
		}
		var dev struct {
			ApiEndpoints []string `json:"apiEndpoints"`
		}
		if err := json.Unmarshal(body, &dev); err != nil {
			return err
		}
		endpoints = dev.ApiEndpoints
		d.Log.Goodf("Added the Kobo %q on BookServer.", d.Name)
	}
	if len(endpoints) == 0 {
		return errors.New("BookServer gave no sync address")
	}
	u, err := url.Parse(endpoints[0])
	if err != nil {
		return err
	}
	_, tok, ok := strings.Cut(u.Path, "/kobo-sync/")
	if !ok || tok == "" {
		return fmt.Errorf("unexpected sync address %q", endpoints[0])
	}
	d.st.Token = strings.Trim(tok, "/")
	return d.save()
}

// ---- sync ----

// SyncResult sums up one sync.
type SyncResult struct {
	Rounds, New, Changed, Removed, States, Tags, Store, Downloads, Failed int
	Highlights                                                            AnnotationResult
	Took                                                                  time.Duration
}

// Sync does what a Kobo does when you tap "Sync now".
func (d *Device) Sync() (SyncResult, error) {
	if err := d.Link(); err != nil {
		return SyncResult{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	start := time.Now()
	var res SyncResult
	progress := func(f string, a ...any) {
		if d.OnProgress != nil {
			d.OnProgress(fmt.Sprintf(f, a...))
		}
	}
	defer func() {
		if d.OnProgress != nil {
			d.OnProgress("")
		}
	}()

	// 1. Start-up: where everything lives.
	progress("Connecting…")
	resp, body, err := d.request(http.MethodGet, d.base()+"/v1/initialization", nil)
	if err != nil {
		return res, fmt.Errorf("start-up request failed: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return res, fmt.Errorf("start-up request answered %s", resp.Status)
	}
	var initDoc struct {
		Resources map[string]any `json:"Resources"`
	}
	if err := json.Unmarshal(body, &initDoc); err != nil || initDoc.Resources == nil {
		return res, fmt.Errorf("start-up answer has no Resources")
	}
	d.st.Resources = initDoc.Resources
	syncURL, _ := initDoc.Resources["library_sync"].(string)
	d.Log.Infof("Start-up: BookServer sent %d addresses.", len(initDoc.Resources))
	if syncURL == "" {
		return res, errors.New("start-up answer has no library_sync address")
	}
	if !strings.HasPrefix(syncURL, d.base()) {
		d.Log.Warnf("The library sync address does not point at BookServer: %s", syncURL)
	}
	for _, k := range []string{"image_url_template", "image_url_quality_template", "image_host"} {
		if s, _ := initDoc.Resources[k].(string); s == "" {
			d.Log.Warnf("Start-up answer is missing %s.", k)
		}
	}

	// 2. Sign-in (once).
	if d.st.AccessToken == "" && !d.authTried && !d.st.NoStore {
		d.authTried = true
		progress("Signing in…")
		resp, body, err := d.request(http.MethodPost, d.base()+"/v1/auth/device", map[string]string{
			"AffiliateName": "Kobo", "AppVersion": AppVersion, "ClientKey": "bookserver-kobosim",
			"DeviceId": d.st.DeviceID, "PlatformId": PlatformID, "UserKey": d.st.UserKey,
		})
		switch {
		case err != nil:
			d.Log.Warnf("Sign-in failed: %v", err)
		case resp.StatusCode != http.StatusOK:
			d.Log.Warnf("Sign-in answered %s (the Kobo store does not know this pretend device; BookServer books still sync).", resp.Status)
		default:
			var a struct {
				AccessToken string `json:"AccessToken"`
			}
			if json.Unmarshal(body, &a) == nil && a.AccessToken != "" {
				d.st.AccessToken = a.AccessToken
				d.Log.Infof("Signed in.")
			} else {
				d.Log.Warnf("Sign-in answer had no AccessToken.")
			}
		}
	}

	// 3. Library sync, round after round.
	var downloads []*Book
	var covers []coverWant
	for round := 1; round <= 200; round++ {
		progress("Syncing library… round %d", round)
		resp, body, err := d.requestH(http.MethodGet, syncURL, nil, map[string]string{"X-Kobo-SyncToken": d.st.SyncToken})
		if err != nil {
			return res, fmt.Errorf("library sync round %d failed: %w", round, err)
		}
		if resp.StatusCode == http.StatusUnauthorized && d.st.AccessToken != "" {
			// A real Kobo renews its store sign-in here. The pretend one has
			// no real store account, so it carries on without one.
			d.Log.Warnf("The Kobo store refused the sign-in (BookServer passed on its 401, as it should). Syncing on without the store.")
			d.st.AccessToken = ""
			d.st.NoStore = true
			_ = d.save()
			resp, body, err = d.requestH(http.MethodGet, syncURL, nil, map[string]string{"X-Kobo-SyncToken": d.st.SyncToken})
			if err != nil {
				return res, fmt.Errorf("library sync round %d failed: %w", round, err)
			}
		}
		if resp.StatusCode != http.StatusOK {
			return res, fmt.Errorf("library sync round %d answered %s", round, resp.Status)
		}
		var entries []map[string]json.RawMessage
		if err := json.Unmarshal(body, &entries); err != nil {
			return res, fmt.Errorf("library sync round %d was not a JSON list: %w", round, err)
		}
		if t := resp.Header.Get("X-Kobo-SyncToken"); t != "" {
			d.st.SyncToken = t
		} else {
			d.Log.Warnf("Library sync round %d sent no X-Kobo-SyncToken.", round)
		}
		more := strings.EqualFold(resp.Header.Get("X-Kobo-Sync"), "continue")
		res.Rounds = round
		before := res
		for _, e := range entries {
			files, asked := d.apply(e, &res)
			downloads = append(downloads, files...)
			covers = append(covers, asked...)
		}
		if len(entries) > 0 || more {
			d.Log.Infof("Sync round %d: %s%s", round, describe(before, res), map[bool]string{true: " More follow.", false: ""}[more])
		}
		_ = d.save()
		if !more {
			break
		}
		if round == 200 {
			d.Log.Badf("Still \"more to come\" after 200 rounds; stopping.")
		}
	}

	// 4. Downloads and covers.
	seen := map[string]bool{}
	todo := downloads[:0]
	for _, b := range downloads {
		if !seen[b.UUID] && d.st.Books[b.UUID] == b {
			seen[b.UUID] = true
			todo = append(todo, b)
		}
	}
	for i, b := range todo {
		progress("Downloading %d of %d: %s", i+1, len(todo), b.Title)
		if err := d.download(b); err != nil {
			res.Failed++
			d.Log.Badf("Download of %q failed: %v", b.Title, err)
		} else {
			res.Downloads++
		}
		d.cover(b)
		_ = d.save()
	}
	for _, c := range covers {
		if d.st.Books[c.b.UUID] == c.b {
			d.fetchCover(c.b, c.id)
		}
	}

	// 5. Highlights, notes and bookmarks.
	progress("Syncing highlights…")
	if hr, err := d.syncAnnotations(); err != nil {
		d.Log.Badf("Highlight sync failed: %v", err)
	} else {
		res.Highlights = hr
		if hr.Sent+hr.Deleted+hr.Received+hr.Lost > 0 {
			d.Log.Infof("Highlights: sent %d, deleted %d, got %d, lost %d.", hr.Sent, hr.Deleted, hr.Received, hr.Lost)
		}
	}

	d.st.LastSync = time.Now()
	res.Took = time.Since(start)
	_ = d.save()
	return res, nil
}

func describe(before, after SyncResult) string {
	var parts []string
	add := func(n int, one, many string) {
		if n == 1 {
			parts = append(parts, "1 "+one)
		} else if n > 1 {
			parts = append(parts, fmt.Sprintf("%d %s", n, many))
		}
	}
	add(after.New-before.New, "new book", "new books")
	add(after.Changed-before.Changed, "changed book", "changed books")
	add(after.Removed-before.Removed, "removed book", "removed books")
	add(after.States-before.States, "reading state", "reading states")
	add(after.Tags-before.Tags, "collection change", "collection changes")
	add(after.Store-before.Store, "Kobo store entry", "Kobo store entries")
	if len(parts) == 0 {
		return "nothing new."
	}
	return strings.Join(parts, ", ") + "."
}

// ---- sync entries ----

type entitlementJSON struct {
	ID        string `json:"Id"`
	IsRemoved bool   `json:"IsRemoved"`
}

type metadataJSON struct {
	EntitlementID string   `json:"EntitlementId"`
	CoverImageID  string   `json:"CoverImageId"`
	Title         string   `json:"Title"`
	Contributors  []string `json:"Contributors"`
	Series        *struct {
		Name   string `json:"Name"`
		Number string `json:"Number"`
	} `json:"Series"`
	DownloadUrls []struct {
		Format string `json:"Format"`
		Size   int64  `json:"Size"`
		URL    string `json:"Url"`
	} `json:"DownloadUrls"`
}

type readingJSON struct {
	EntitlementID string `json:"EntitlementId"`
	LastModified  string `json:"LastModified"`
	StatusInfo    struct {
		Status string `json:"Status"`
	} `json:"StatusInfo"`
	CurrentBookmark struct {
		ProgressPercent *float64                              `json:"ProgressPercent"`
		Location        *struct{ Value, Type, Source string } `json:"Location"`
	} `json:"CurrentBookmark"`
	Statistics struct {
		SpentReadingMinutes *int64 `json:"SpentReadingMinutes"`
	} `json:"Statistics"`
}

type tagJSON struct {
	ID    string `json:"Id"`
	Name  string `json:"Name"`
	Items []struct {
		RevisionID string `json:"RevisionId"`
		Type       string `json:"Type"`
	} `json:"Items"`
}

// coverWant is a cover to fetch, under the id the book had when it was asked for.
type coverWant struct {
	b  *Book
	id string
}

// apply handles one sync entry; it returns books that need a download, and
// covers to fetch without one.
func (d *Device) apply(e map[string]json.RawMessage, res *SyncResult) (download []*Book, covers []coverWant) {
	for kind, raw := range e {
		switch kind {
		case "NewEntitlement", "ChangedEntitlement":
			var v struct {
				BookEntitlement *entitlementJSON `json:"BookEntitlement"`
				BookMetadata    *metadataJSON    `json:"BookMetadata"`
				ReadingState    *readingJSON     `json:"ReadingState"`
			}
			if err := json.Unmarshal(raw, &v); err != nil || v.BookEntitlement == nil || v.BookEntitlement.ID == "" {
				d.Log.Badf("%s without a usable BookEntitlement.", kind)
				continue
			}
			id := v.BookEntitlement.ID
			if v.BookEntitlement.IsRemoved {
				if b := d.st.Books[id]; b != nil {
					d.Log.Infof("Removed %q from the device (BookServer said so).", b.Title)
					d.removeLocal(b)
					res.Removed++
				}
				continue
			}
			b := d.st.Books[id]
			isNew := b == nil
			if v.BookMetadata == nil {
				if isNew {
					d.st.Books[id] = &Book{N: d.nextN(), UUID: id, Title: "Kobo store book " + short(id), Store: true, Status: "ReadyToRead", Added: time.Now()}
					res.Store++
				}
				continue
			}
			if !isNew && kind == "ChangedEntitlement" {
				// Like a real Kobo (Libra 2, 2026-12-24): it fetches the cover
				// if it has none under the book's id, and a file of another
				// size. The details stay until a ChangedProductMetadata.
				if b.CoverID != b.ImageID {
					covers = append(covers, coverWant{b, b.ImageID})
				}
				for _, u := range v.BookMetadata.DownloadUrls {
					if u.Format == b.Format && u.Size != b.FileSize {
						d.Log.Infof("New file for %q.", b.Title)
						b.NeedsFile = true
						download = append(download, b)
						break
					}
				}
				continue
			}
			if isNew {
				b = &Book{N: d.nextN(), UUID: id, Status: "ReadyToRead", Added: time.Now()}
				d.st.Books[id] = b
				res.New++
				if kind == "ChangedEntitlement" {
					d.Log.Warnf("ChangedEntitlement for a book the device did not have: %q.", v.BookMetadata.Title)
				}
			} else {
				res.Changed++
			}
			d.setMetadata(b, v.BookMetadata)
			if isNew {
				d.Log.Goodf("New book: %s", bookLine(b))
			} else {
				d.Log.Infof("Changed book: %s", bookLine(b))
			}
			if b.DownloadURL != "" {
				b.NeedsFile = true
				download = append(download, b)
			} else {
				d.Log.Badf("%q has no download address.", b.Title)
			}
			if v.ReadingState != nil {
				d.setReading(b, v.ReadingState, false)
			} else if kind == "NewEntitlement" {
				d.Log.Warnf("New book %q came without a ReadingState.", b.Title)
			}
		case "ChangedProductMetadata":
			var v struct {
				BookMetadata *metadataJSON `json:"BookMetadata"`
			}
			if json.Unmarshal(raw, &v) != nil || v.BookMetadata == nil {
				d.Log.Badf("ChangedProductMetadata without BookMetadata.")
				continue
			}
			if b := d.st.Books[v.BookMetadata.EntitlementID]; b != nil {
				d.setMetadata(b, v.BookMetadata)
				res.Changed++
				d.Log.Infof("Book details changed: %s", bookLine(b))
			}
		case "ChangedReadingState":
			var v struct {
				ReadingState *readingJSON `json:"ReadingState"`
			}
			if json.Unmarshal(raw, &v) != nil || v.ReadingState == nil {
				d.Log.Badf("ChangedReadingState without ReadingState.")
				continue
			}
			b := d.st.Books[v.ReadingState.EntitlementID]
			if b == nil {
				d.Log.Warnf("Reading state for a book the device does not have (%s).", short(v.ReadingState.EntitlementID))
				continue
			}
			d.setReading(b, v.ReadingState, true)
			res.States++
		case "NewTag", "ChangedTag":
			var v struct {
				Tag *tagJSON `json:"Tag"`
			}
			if json.Unmarshal(raw, &v) != nil || v.Tag == nil || v.Tag.ID == "" {
				d.Log.Badf("%s without a Tag.", kind)
				continue
			}
			t := &Tag{ID: v.Tag.ID, Name: v.Tag.Name}
			missing, ignored := 0, 0
			for _, it := range v.Tag.Items {
				if it.Type != "ProductRevisionTagItem" {
					ignored++ // as a real Kobo does: the collection comes, without the book
					continue
				}
				t.Items = append(t.Items, it.RevisionID)
				if d.st.Books[it.RevisionID] == nil {
					missing++
				}
			}
			_, had := d.st.Tags[t.ID]
			d.st.Tags[t.ID] = t
			res.Tags++
			verb := "New collection"
			if had {
				verb = "Collection changed"
			}
			d.Log.Goodf("%s: %q with %d book(s).", verb, t.Name, len(t.Items))
			if ignored > 0 {
				d.Log.Badf("Collection %q: %d item(s) ignored, their Type is not ProductRevisionTagItem.", t.Name, ignored)
			}
			if missing > 0 {
				d.Log.Warnf("Collection %q lists %d book(s) the device does not have.", t.Name, missing)
			}
		case "DeletedTag":
			var v struct {
				Tag *tagJSON `json:"Tag"`
			}
			if json.Unmarshal(raw, &v) != nil || v.Tag == nil {
				d.Log.Badf("DeletedTag without a Tag.")
				continue
			}
			if t := d.st.Tags[v.Tag.ID]; t != nil {
				d.Log.Infof("Collection %q deleted.", t.Name)
				delete(d.st.Tags, v.Tag.ID)
				res.Tags++
			}
		default:
			d.Log.Warnf("Unknown sync entry %q (a real Kobo ignores it).", kind)
		}
	}
	return download, covers
}

func (d *Device) nextN() int {
	n := d.st.NextN
	d.st.NextN++
	return n
}

func (d *Device) setMetadata(b *Book, m *metadataJSON) {
	if m.Title == "" {
		d.Log.Warnf("Book %s has no title.", short(b.UUID))
	}
	b.Title = m.Title
	b.ImageID = m.CoverImageID
	b.CoverOK = b.CoverID != "" && b.CoverID == b.ImageID // none is kept under a new id
	b.Authors = m.Contributors
	b.Series, b.SeriesNum = "", ""
	if m.Series != nil {
		b.Series, b.SeriesNum = m.Series.Name, m.Series.Number
	}
	old := b.DownloadURL
	b.DownloadURL, b.Format, b.Size = "", "", 0
	for _, u := range m.DownloadUrls {
		if b.DownloadURL == "" || u.Format == "KEPUB" {
			b.DownloadURL, b.Format, b.Size = u.URL, u.Format, u.Size
		}
	}
	if old != "" && old != b.DownloadURL {
		b.FileSize = 0
	}
}

func (d *Device) setReading(b *Book, r *readingJSON, announce bool) {
	old := b.Status
	if to := r.offer(); announce && to != nil && b.Place != "" && b.Status != "ReadyToRead" {
		// The place of a book that was opened here is not moved behind the
		// reader's back: opening it asks (places.go).
		b.Status = r.StatusInfo.Status
		d.Log.Goodf("BookServer knows a newer place in %q (%.0f%%); opening it asks whether to go there.", b.Title, to.Progress)
		return
	}
	b.Modified = r.modified()
	if s := r.StatusInfo.Status; s != "" {
		b.Status = s
	}
	if p := r.CurrentBookmark.ProgressPercent; p != nil {
		b.Progress = *p
	}
	b.Place = ""
	if l := r.CurrentBookmark.Location; l != nil && l.Type == "KoboSpan" {
		b.Place = l.Source + "#" + l.Value
	}
	if b.Place == "" && b.Status == "Reading" && b.Progress > 0 {
		d.Log.Warnf("%q shows %.0f%% but has no place to open at: a real Kobo opens it at the start.", b.Title, b.Progress)
	}
	if m := r.Statistics.SpentReadingMinutes; m != nil {
		b.Minutes = *m
	}
	if announce {
		d.Log.Goodf("Reading state from BookServer: %q is now %s%s.", b.Title, statusWord(b.Status), progressWord(b))
	} else if b.Status != "ReadyToRead" && old != b.Status {
		d.Log.Infof("  …already %s%s on BookServer.", statusWord(b.Status), progressWord(b))
	}
}

func (d *Device) download(b *Book) error {
	resp, body, err := d.request(http.MethodGet, b.DownloadURL, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	if !bytes.HasPrefix(body, []byte("PK\x03\x04")) {
		return errors.New("the file is not an EPUB/KEPUB (not a zip file)")
	}
	if !bytes.Contains(body[:min(len(body), 200)], []byte("application/epub+zip")) {
		d.Log.Warnf("%q: the file does not start with the EPUB mimetype entry.", b.Title)
	}
	if b.Size > 0 && int64(len(body)) != b.Size {
		d.Log.Warnf("%q: BookServer announced %d bytes but sent %d.", b.Title, b.Size, len(body))
	}
	if err := os.WriteFile(d.bookPath(b), body, 0o644); err != nil {
		return err
	}
	b.FileSize = int64(len(body))
	b.NeedsFile = false
	d.Log.Infof("Downloaded %q (%s, %s).", b.Title, b.Format, kb(b.FileSize))
	return nil
}

// cover fetches the large cover a book is kept with, once per cover id, like a
// real Kobo: when the book is new or downloaded, or on a ChangedEntitlement,
// with no retry. New details with a new id alone fetch nothing.
func (d *Device) cover(b *Book) { d.fetchCover(b, b.ImageID) }

func (d *Device) fetchCover(b *Book, id string) {
	if id == "" {
		d.Log.Warnf("%q has no cover id.", b.Title)
		return
	}
	if b.CoverID == id {
		return // kept already
	}
	b.CoverOK = false
	if d.LoseCovers {
		return
	}
	tpl, _ := d.st.Resources["image_url_quality_template"].(string)
	if tpl == "" {
		return
	}
	u := strings.NewReplacer("{ImageId}", id, "{width}", "1264", "{height}", "1680", "{Quality}", "85", "{IsGreyscale}", "true").Replace(tpl)
	resp, body, err := d.request(http.MethodGet, u, nil)
	switch {
	case err != nil:
		d.Log.Warnf("Cover of %q failed: %v", b.Title, err)
	case resp.StatusCode == http.StatusNotFound:
		b.CoverOK = false // no cover: the Kobo shows its own
	case resp.StatusCode != http.StatusOK:
		d.Log.Warnf("Cover of %q answered %s.", b.Title, resp.Status)
	case !bytes.HasPrefix(body, []byte{0xFF, 0xD8}):
		d.Log.Warnf("Cover of %q is not a JPEG.", b.Title)
	case len(body) > 2<<20:
		// A real Kobo hangs on it for two minutes and does not keep it.
		d.Log.Badf("Cover of %q is too large (%s): a real Kobo does not keep it.", b.Title, kb(int64(len(body))))
	default:
		b.CoverOK, b.CoverID = id == b.ImageID, id
	}
}

func (d *Device) bookPath(b *Book) string {
	return filepath.Join(d.Dir, "books", b.UUID+".kepub.epub")
}

func (d *Device) removeLocal(b *Book) {
	_ = os.Remove(d.bookPath(b))
	delete(d.st.Books, b.UUID)
	for _, t := range d.st.Tags {
		for i, u := range t.Items {
			if u == b.UUID {
				t.Items = append(t.Items[:i], t.Items[i+1:]...)
				break
			}
		}
	}
}

// ---- things you do on the device ----

// byDistance lets the minutes follow from the distance read.
const byDistance = -1

// SetReading is reading a book: status, progress and the minutes it took go to
// BookServer right away, like a Kobo on Wi-Fi does.
func (d *Device) SetReading(n int, status string, progress float64, minutes int) (*Book, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	b := d.st.ByN(n)
	if b == nil {
		return nil, fmt.Errorf("there is no book %d", n)
	}
	if b.Store {
		return nil, errors.New("that is a Kobo store book")
	}
	now := time.Now().UTC()
	if status == "Reading" && b.Status != "Reading" {
		b.Opened = now
	}
	spent := b.Minutes
	if progress > b.Progress {
		spent += int64((progress - b.Progress) * 3) // about 5 hours a book
	}
	if minutes != byDistance {
		spent = b.Minutes + int64(minutes)
	}
	b.Status, b.Progress, b.Minutes = status, progress, spent
	if file, span, _, ok := d.placeAt(b, progress/100); ok {
		b.Place = file + "#" + span
	}
	b.Offer = nil
	return b, d.report(b, now)
}

// report sends the book's reading state, as of now.
func (d *Device) report(b *Book, now time.Time) error {
	b.Modified = now
	_ = d.save()
	ts := now.Format("2006-01-02T15:04:05.0000000Z")
	remaining := int64((100 - b.Progress) * 3)
	place := map[string]any{"Value": "kobo.1.1", "Type": "KoboSpan", "Source": "OEBPS/Text/chapter.xhtml"} // no file to look it up in
	if file, span, ok := strings.Cut(b.Place, "#"); ok {
		place["Source"], place["Value"] = file, span
	}
	body := map[string]any{"ReadingStates": []any{map[string]any{
		"EntitlementId": b.UUID,
		"LastModified":  ts,
		"CurrentBookmark": map[string]any{
			"LastModified": ts, "ProgressPercent": b.Progress, "ContentSourceProgressPercent": b.Progress, "Location": place,
		},
		"Statistics": map[string]any{"LastModified": ts, "SpentReadingMinutes": b.Minutes, "RemainingTimeMinutes": remaining},
		"StatusInfo": map[string]any{"LastModified": ts, "Status": b.Status, "TimesStartedReading": 1},
	}}}
	if err := d.linked(); err != nil {
		return err
	}
	resp, data, err := d.request(http.MethodPut, d.base()+"/v1/library/"+b.UUID+"/state", body)
	if err != nil {
		return fmt.Errorf("sending the reading state failed: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("BookServer answered the reading state with %s", resp.Status)
	}
	var out struct {
		RequestResult string `json:"RequestResult"`
	}
	if json.Unmarshal(data, &out) != nil || out.RequestResult != "Success" {
		return fmt.Errorf("BookServer's answer was not a success: %s", strings.TrimSpace(string(data)))
	}
	return nil
}

// Remove is deleting a book on the device.
func (d *Device) Remove(n int) (*Book, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	b := d.st.ByN(n)
	if b == nil {
		return nil, fmt.Errorf("there is no book %d", n)
	}
	if err := d.linked(); err != nil {
		return b, err
	}
	resp, _, err := d.request(http.MethodDelete, d.base()+"/v1/library/"+b.UUID, nil)
	if err != nil {
		return b, err
	}
	if resp.StatusCode >= 300 {
		return b, fmt.Errorf("BookServer answered %s", resp.Status)
	}
	d.removeLocal(b)
	return b, d.save()
}

func (d *Device) linked() error {
	if d.st.Token == "" {
		return errors.New("not linked to BookServer yet; run sync first")
	}
	return nil
}

// Reset is a factory reset: the device forgets everything but its sync link.
func (d *Device) Reset() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_ = os.RemoveAll(filepath.Join(d.Dir, "books"))
	_ = os.MkdirAll(filepath.Join(d.Dir, "books"), 0o755)
	d.st = State{Server: d.st.Server, Token: d.st.Token, NoStore: d.st.NoStore}
	d.authTried = false
	d.fresh()
	return d.save()
}

// ---- words ----

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func kb(n int64) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KB", (n+1023)/1024)
}

func bookLine(b *Book) string {
	s := fmt.Sprintf("#%d %q", b.N, b.Title)
	if len(b.Authors) > 0 {
		s += " by " + strings.Join(b.Authors, ", ")
	}
	return s
}

func statusWord(s string) string {
	switch s {
	case "Reading":
		return "reading"
	case "Finished":
		return "finished"
	}
	return "unread"
}

func progressWord(b *Book) string {
	if b.Status == "Reading" {
		return fmt.Sprintf(" (%.0f%%)", b.Progress)
	}
	return ""
}
