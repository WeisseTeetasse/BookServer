package kobosim

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Highlights, notes and bookmarks on the pretend Kobo (feat/highlights).
//
// Like a real Kobo, it keeps them itself and syncs them with its "reading
// services" (reading_services_host from start-up) after the library sync:
// PATCH for books with changes made on the device, then checkforchanges, a
// hundred books at a time, then GET for books the server says changed (the
// order seen from firmware 4.38). The GET answer replaces the
// book's set on the device, as on a real Kobo, so a server that sends too
// little makes it lose highlights; the pretend Kobo reports that loudly.

// Annotation is one highlight, note or bookmark on the pretend device.
type Annotation struct {
	ID              string    `json:"id"`
	Book            string    `json:"book"` // book uuid
	Type            string    `json:"type"` // highlight | note | dogear
	Text            string    `json:"text,omitempty"`
	Note            string    `json:"note,omitempty"`
	ChapterFile     string    `json:"chapterFile"`
	ChapterTitle    string    `json:"chapterTitle,omitempty"`
	ChapterProgress float64   `json:"chapterProgress"`
	StartPath       string    `json:"startPath"`
	StartChar       int       `json:"startChar"`
	EndPath         string    `json:"endPath"`
	EndChar         int       `json:"endChar"`
	Modified        time.Time `json:"modified"`
	Dirty           bool      `json:"dirty,omitempty"` // not uploaded yet
}

func (a *Annotation) json() map[string]any {
	span := map[string]any{
		"chapterFilename": a.ChapterFile, "chapterProgress": a.ChapterProgress, "chapterTitle": a.ChapterTitle,
		"startPath": a.StartPath, "startChar": a.StartChar, "endPath": a.EndPath, "endChar": a.EndChar,
	}
	out := map[string]any{
		"id": a.ID, "type": a.Type, "highlightedText": a.Text, "location": map[string]any{"span": span},
		"clientLastModifiedUtc": a.Modified.UTC().Format("2006-01-02T15:04:05Z"), "attachments": map[string]any{}, "context": nil,
	}
	if a.Note != "" {
		out["noteText"] = a.Note
	}
	return out
}

func fromJSON(book string, raw json.RawMessage) (*Annotation, bool) {
	var v struct {
		ID              string  `json:"id"`
		Type            string  `json:"type"`
		HighlightedText string  `json:"highlightedText"`
		NoteText        *string `json:"noteText"`
		Location        struct {
			Span struct {
				ChapterFilename string  `json:"chapterFilename"`
				ChapterTitle    string  `json:"chapterTitle"`
				ChapterProgress float64 `json:"chapterProgress"`
				StartPath       string  `json:"startPath"`
				StartChar       int     `json:"startChar"`
				EndPath         string  `json:"endPath"`
				EndChar         int     `json:"endChar"`
			} `json:"span"`
		} `json:"location"`
		Modified string `json:"clientLastModifiedUtc"`
	}
	if json.Unmarshal(raw, &v) != nil || v.ID == "" {
		return nil, false
	}
	sp := v.Location.Span
	a := &Annotation{ID: v.ID, Book: book, Type: strings.ToLower(v.Type), Text: v.HighlightedText, ChapterFile: sp.ChapterFilename,
		ChapterTitle: sp.ChapterTitle, ChapterProgress: sp.ChapterProgress, StartPath: sp.StartPath, StartChar: sp.StartChar,
		EndPath: sp.EndPath, EndChar: sp.EndChar}
	if v.NoteText != nil {
		a.Note = *v.NoteText
	}
	a.Modified, _ = time.Parse(time.RFC3339Nano, v.Modified)
	return a, true
}

// Annotations of a book (all books when uuid is ""), in the order made.
func (s State) AnnotationsOf(book string) []*Annotation {
	var out []*Annotation
	for _, a := range s.Annotations {
		if book == "" || a.Book == book {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Modified.Equal(out[j].Modified) {
			return out[i].Modified.Before(out[j].Modified)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ---- making them ----

var (
	koboSpanRe = regexp.MustCompile(`(?s)<span[^>]*\bid="(kobo\.\d+\.\d+)"[^>]*>(.*?)</span>`)
	titleRe    = regexp.MustCompile(`(?is)<h[1-3][^>]*>(.*?)</h[1-3]>`)
	anyTagRe   = regexp.MustCompile(`(?s)<[^>]*>`)
)

type spanText struct {
	file, id, text, chapter string
	progress                float64
}

// spans reads the KEPUB's kobo spans (the bits a real Kobo can highlight).
func (d *Device) spans(b *Book) ([]spanText, error) {
	zr, err := zip.OpenReader(d.bookPath(b))
	if err != nil {
		return nil, errors.New("the book is not downloaded yet; run sync first")
	}
	defer zr.Close()
	var out []spanText
	for _, f := range zr.File {
		n := strings.ToLower(f.Name)
		if !(strings.HasSuffix(n, ".xhtml") || strings.HasSuffix(n, ".html") || strings.HasSuffix(n, ".htm")) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(rc, 16<<20))
		rc.Close()
		chapter := ""
		if m := titleRe.FindSubmatch(data); m != nil {
			chapter = strings.Join(strings.Fields(anyTagRe.ReplaceAllString(string(m[1]), "")), " ")
		}
		all := koboSpanRe.FindAllSubmatchIndex(data, -1)
		for _, m := range all {
			text := strings.Join(strings.Fields(anyTagRe.ReplaceAllString(string(data[m[4]:m[5]]), "")), " ")
			text = strings.NewReplacer("&amp;", "&", "&#160;", " ", "&nbsp;", " ", "&quot;", `"`, "&#39;", "'").Replace(text)
			out = append(out, spanText{file: f.Name, id: string(data[m[2]:m[3]]), text: text, chapter: chapter,
				progress: float64(m[0]) / float64(max(len(data), 1))})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no Kobo spans in the book (not a KEPUB?)")
	}
	return out, nil
}

// Annotate makes a highlight (note "" ), a note, or a bookmark (kind
// "dogear") in book n. find picks the sentence (any part of it); empty
// picks one at random.
func (d *Device) Annotate(n int, kind, find, note string) (*Book, *Annotation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	b := d.st.ByN(n)
	if b == nil {
		return nil, nil, fmt.Errorf("there is no book %d", n)
	}
	spans, err := d.spans(b)
	if err != nil {
		return b, nil, err
	}
	var pick *spanText
	if find != "" {
		lf := strings.ToLower(find)
		for i := range spans {
			if strings.Contains(strings.ToLower(spans[i].text), lf) {
				pick = &spans[i]
				break
			}
		}
		if pick == nil {
			return b, nil, fmt.Errorf("%q is not in the book", find)
		}
	} else {
		var good []int
		for i, s := range spans {
			if l := len(s.text); l >= 40 && l <= 400 {
				good = append(good, i)
			}
		}
		if len(good) == 0 {
			for i := range spans {
				good = append(good, i)
			}
		}
		pick = &spans[good[rand.IntN(len(good))]]
	}
	esc := "span#" + strings.ReplaceAll(pick.id, ".", `\.`)
	a := &Annotation{ID: uuid.NewString(), Book: b.UUID, Type: kind, ChapterFile: pick.file, ChapterTitle: pick.chapter,
		ChapterProgress: pick.progress, StartPath: esc, EndPath: esc, EndChar: len([]rune(pick.text)),
		Modified: time.Now().UTC().Truncate(time.Second), Dirty: true}
	switch kind {
	case "dogear":
		a.StartPath = pick.file + "#" + pick.id
		a.EndPath, a.EndChar = a.StartPath, 0
	default:
		a.Text = pick.text
		if note != "" {
			a.Type, a.Note = "note", note
		}
	}
	if d.st.Annotations == nil {
		d.st.Annotations = map[string]*Annotation{}
	}
	d.st.Annotations[a.ID] = a
	return b, a, d.save()
}

// Unannotate deletes an annotation (by the start of its id).
func (d *Device) Unannotate(prefix string) (*Annotation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var found *Annotation
	for id, a := range d.st.Annotations {
		if strings.HasPrefix(id, prefix) {
			if found != nil {
				return nil, fmt.Errorf("%q matches more than one; give more of the id", prefix)
			}
			found = a
		}
	}
	if found == nil {
		return nil, fmt.Errorf("no highlight with id %q", prefix)
	}
	delete(d.st.Annotations, found.ID)
	if d.st.DeletedAnnotations == nil {
		d.st.DeletedAnnotations = map[string][]string{}
	}
	d.st.DeletedAnnotations[found.Book] = append(d.st.DeletedAnnotations[found.Book], found.ID)
	return found, d.save()
}

// ---- syncing them ----

// AnnotationResult sums up the annotation part of a sync.
type AnnotationResult struct {
	Sent, Deleted, Received, Lost int
}

// checkBatch is how many books a Kobo asks about at a time.
const checkBatch = 100

// syncAnnotations runs after the library sync (with d.mu held).
func (d *Device) syncAnnotations() (AnnotationResult, error) {
	var res AnnotationResult
	host, _ := d.st.Resources["reading_services_host"].(string)
	if host == "" || !strings.HasPrefix(host, d.st.Server) {
		return res, nil // Kobo's own cloud: nothing a pretend Kobo can reach
	}
	host = strings.TrimRight(host, "/")
	books := d.st.Sorted()

	// 1. Upload what changed here.
	for _, b := range books {
		var up []map[string]any
		for _, a := range d.st.AnnotationsOf(b.UUID) {
			if a.Dirty {
				up = append(up, a.json())
			}
		}
		del := d.st.DeletedAnnotations[b.UUID]
		if len(up) == 0 && len(del) == 0 {
			continue
		}
		send := map[string]any{} // without what is empty
		if len(up) > 0 {
			send["updatedAnnotations"] = up
		}
		if len(del) > 0 {
			send["deletedAnnotationIds"] = del
		}
		resp, _, err := d.request(http.MethodPatch, host+"/api/v3/content/"+b.UUID+"/annotations", send)
		if err != nil {
			return res, fmt.Errorf("uploading highlights of %q failed: %w", b.Title, err)
		}
		if resp.StatusCode >= 300 {
			d.Log.Badf("Uploading highlights of %q answered %s.", b.Title, resp.Status)
			continue
		}
		for _, a := range d.st.AnnotationsOf(b.UUID) {
			a.Dirty = false
		}
		delete(d.st.DeletedAnnotations, b.UUID)
		res.Sent += len(up)
		res.Deleted += len(del)
	}

	// 2. Which books changed on the server?
	var changed []string
	for part := range slices.Chunk(books, checkBatch) {
		var check []map[string]string
		for _, b := range part {
			etag := d.st.AnnotationETags[b.UUID]
			if etag == "" {
				etag = `W/"0"`
			}
			check = append(check, map[string]string{"ContentId": b.UUID, "etag": etag})
		}
		resp, body, err := d.request(http.MethodPost, host+"/api/v3/content/checkforchanges", check)
		if err != nil {
			return res, fmt.Errorf("checking highlights failed: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			return res, fmt.Errorf("checking highlights answered %s", resp.Status)
		}
		changed = append(changed, contentIDList(body)...)
	}

	// 3. Download books the server says changed; that set replaces ours.
	for _, id := range changed {
		b := d.st.Books[id]
		if b == nil {
			continue
		}
		resp, body, err := d.request(http.MethodGet, host+"/api/v3/content/"+id+"/annotations?limit=100", nil)
		if err != nil {
			return res, fmt.Errorf("downloading highlights failed: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			d.Log.Infof("Highlights of %q: the server answered %s (kept the device's copy).", b.Title, resp.Status)
			continue
		}
		var doc struct {
			Annotations []json.RawMessage `json:"annotations"`
		}
		if err := json.Unmarshal(body, &doc); err != nil {
			d.Log.Badf("Highlights of %q were not JSON.", b.Title)
			continue
		}
		keep := map[string]bool{}
		for _, raw := range doc.Annotations {
			if a, ok := fromJSON(id, raw); ok {
				keep[a.ID] = true
				if _, had := d.st.Annotations[a.ID]; !had {
					res.Received++
				}
				d.st.Annotations[a.ID] = a
			}
		}
		for aid, a := range d.st.Annotations {
			if a.Book == id && !keep[aid] {
				delete(d.st.Annotations, aid)
				res.Lost++
				d.Log.Badf("LOST a highlight in %q: the server's answer did not have it (a real Kobo deletes it too).", b.Title)
			}
		}
		if e := resp.Header.Get("ETag"); e != "" {
			if d.st.AnnotationETags == nil {
				d.st.AnnotationETags = map[string]string{}
			}
			d.st.AnnotationETags[id] = e
		}
	}
	return res, nil
}

func contentIDList(body []byte) []string {
	var ids []string
	if json.Unmarshal(body, &ids) == nil {
		return ids
	}
	var objs []struct {
		ContentID string `json:"ContentId"`
	}
	_ = json.Unmarshal(body, &objs)
	ids = nil // a failed decode above can leave empty strings behind
	for _, o := range objs {
		ids = append(ids, o.ContentID)
	}
	return ids
}
