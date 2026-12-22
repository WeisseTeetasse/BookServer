package kobosim

// Opening and closing books the way a real Kobo does (Libra 2, 2026-12-22):
// a book that is opened asks BookServer for its reading state. When that is
// newer than the Kobo's own and names another place, the Kobo asks whether to
// go there. Closing the book reports the place it is at, with a new time,
// also when no page was turned.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"bookserver/internal/epub"
)

// Offer is a newer place the Kobo asks about.
type Offer struct {
	Place    string    `json:"place"`
	Progress float64   `json:"progress"`
	Modified time.Time `json:"modified"`
}

// nextPage turns to the place one percent further.
const nextPage = -1

func (r *readingJSON) modified() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, r.LastModified)
	return t
}

// offer is the place in a state of a book that is being read; nil: none.
func (r *readingJSON) offer() *Offer {
	l, p := r.CurrentBookmark.Location, r.CurrentBookmark.ProgressPercent
	if r.StatusInfo.Status != "Reading" || l == nil || l.Type != "KoboSpan" || p == nil {
		return nil
	}
	return &Offer{Place: l.Source + "#" + l.Value, Progress: *p, Modified: r.modified()}
}

// placeAt is the place a part of the way (0..1) through the downloaded book.
func (d *Device) placeAt(b *Book, part float64) (file, span string, percent float64, ok bool) {
	e, err := epub.Open(d.bookPath(b))
	if err != nil {
		return "", "", 0, false
	}
	defer e.Close()
	p, ok := e.KoboPlace(part)
	if !ok {
		return "", "", 0, false
	}
	m, ok := e.Measure(p.File)
	if !ok {
		return "", "", 0, false
	}
	_, at, _ := m.At(p.Span)
	return p.File, p.Span, math.Floor(at * 100), true
}

// Open opens a book: BookServer is asked for its state, and a newer place
// becomes the book's Offer.
func (d *Device) Open(n int) (*Book, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	b := d.st.ByN(n)
	if b == nil {
		return nil, fmt.Errorf("there is no book %d", n)
	}
	if b.Store {
		return nil, errors.New("that is a Kobo store book")
	}
	d.st.Open, b.Offer = b.UUID, nil
	if b.Status != "Reading" {
		b.Status, b.Opened = "Reading", time.Now().UTC()
	}
	r, err := d.askState(b)
	if err != nil {
		d.Log.Warnf("%q opens without asking BookServer: %v", b.Title, err) // no Wi-Fi: it just opens
	} else if o := r.offer(); o != nil && o.Place != b.Place && o.Modified.After(b.Modified.Truncate(time.Second)) {
		b.Offer = o
	}
	return b, d.save()
}

func (d *Device) askState(b *Book) (*readingJSON, error) {
	if err := d.linked(); err != nil {
		return nil, err
	}
	resp, data, err := d.request(http.MethodGet, d.base()+"/v1/library/"+b.UUID+"/state", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	var states []readingJSON
	if err := json.Unmarshal(data, &states); err != nil || len(states) != 1 {
		return nil, fmt.Errorf("the answer is no reading state: %s", strings.TrimSpace(string(data)))
	}
	return &states[0], nil
}

// opened is the open book.
func (d *Device) opened() (*Book, error) {
	b := d.st.Books[d.st.Open]
	if b == nil {
		return nil, errors.New("no book is open; type open and its number")
	}
	return b, nil
}

// Answer says yes or no to the newer place.
func (d *Device) Answer(yes bool) (*Book, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	b, err := d.opened()
	if err != nil {
		return nil, err
	}
	if b.Offer == nil {
		return nil, errors.New("the Kobo asked nothing")
	}
	if yes {
		b.Place, b.Progress = b.Offer.Place, b.Offer.Progress
	}
	b.Offer = nil
	return b, d.save()
}

// Turn reads on in the open book, to a percent or one further (nextPage).
func (d *Device) Turn(to int) (*Book, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	b, err := d.opened()
	if err != nil {
		return nil, err
	}
	if b.Offer != nil {
		return nil, errors.New("the Kobo asks about the newer place; type yes or no")
	}
	part := float64(to) / 100
	if to == nextPage {
		part = min(b.Progress/100+0.01, 1)
	}
	file, span, percent, ok := d.placeAt(b, part)
	if !ok {
		return nil, errors.New("the book is not downloaded yet; run sync first")
	}
	b.Place, b.Progress = file+"#"+span, percent
	return b, d.save()
}

// Close closes the open book after some minutes in it and reports it.
func (d *Device) Close(minutes int) (*Book, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	b, err := d.opened()
	if err != nil {
		return nil, err
	}
	d.st.Open, b.Offer = "", nil
	b.Minutes += int64(minutes)
	return b, d.report(b, time.Now().UTC())
}
