package kobo

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"bookserver/internal/store"
)

// The JSON the Kobo expects. Field names and values are Kobo's.

type obj = map[string]any

func ts(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

func parseTS(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05Z", "2006-01-02T15:04:05.0000000Z"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// servedFile is the file a Kobo gets for a book: the KEPUB, or the EPUB when
// conversion failed. ok=false while the KEPUB is still being made.
func servedFile(b *store.BookMeta) (format string, f store.MetaFile, ok bool) {
	if k, has := b.Files["kepub"]; has {
		return "kepub", k, true
	}
	if e, has := b.Files["epub"]; has && b.Kepub != nil && b.Kepub.Error != "" {
		return "epub", e, true
	}
	return "", store.MetaFile{}, false
}

// bookVersion changes whenever what the Kobo shows or downloads changes.
func bookVersion(b *store.BookMeta) string {
	_, f, _ := servedFile(b)
	data, _ := json.Marshal([]any{b.Title, b.Subtitle, b.Authors, b.Series, b.SeriesIndex, b.Description,
		b.Language, b.Publisher, b.PublishedDate, b.ISBN, b.CoverVersion, f.SHA256})
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:12])
}

func entitlement(b *store.BookMeta, removed bool) obj {
	return obj{
		"Accessibility":       "Full",
		"ActivePeriod":        obj{"From": ts(time.Now())},
		"Created":             ts(b.AddedAt),
		"CrossRevisionId":     b.UUID,
		"Id":                  b.UUID,
		"IsRemoved":           removed,
		"IsHiddenFromArchive": false,
		"IsLocked":            false,
		"LastModified":        ts(b.UpdatedAt),
		"OriginCategory":      "Imported",
		"RevisionId":          b.UUID,
		"Status":              "Active",
	}
}

// removedEntitlement tells the Kobo to drop a book we know only by uuid.
func removedEntitlement(bookUUID string) obj {
	now := ts(time.Now())
	return obj{
		"Accessibility": "Full", "ActivePeriod": obj{"From": now}, "Created": now,
		"CrossRevisionId": bookUUID, "Id": bookUUID, "IsRemoved": true, "IsHiddenFromArchive": false,
		"IsLocked": false, "LastModified": now, "OriginCategory": "Imported", "RevisionId": bookUUID, "Status": "Active",
	}
}

// metadata is a book as the Kobo shows it; cover is its image id (covers.go).
func metadata(b *store.BookMeta, base, cover string) obj {
	format, f, _ := servedFile(b)
	var urls []obj
	switch format {
	case "kepub":
		urls = append(urls, obj{"Format": "KEPUB", "Size": f.Size, "Url": base + "/download/" + b.UUID + "/kepub", "Platform": "Generic"})
	case "epub":
		for _, kf := range []string{"EPUB3", "EPUB"} {
			urls = append(urls, obj{"Format": kf, "Size": f.Size, "Url": base + "/download/" + b.UUID + "/epub", "Platform": "Generic"})
		}
	}
	lang := b.Language
	if lang == "" {
		lang = "en"
	}
	if i := strings.IndexAny(lang, "-_"); i > 0 {
		lang = lang[:i]
	}
	m := obj{
		"Categories":              []string{"00000000-0000-0000-0000-000000000001"},
		"CoverImageId":            cover,
		"CrossRevisionId":         b.UUID,
		"CurrentDisplayPrice":     obj{"CurrencyCode": "USD", "TotalAmount": 0},
		"CurrentLoveDisplayPrice": obj{"TotalAmount": 0},
		"Description":             b.Description,
		"DownloadUrls":            urls,
		"EntitlementId":           b.UUID,
		"ExternalIds":             []string{},
		"Genre":                   "00000000-0000-0000-0000-000000000001",
		"IsEligibleForKoboLove":   false,
		"IsInternetArchive":       false,
		"IsPreOrder":              false,
		"IsSocialEnabled":         true,
		"Language":                lang,
		"PhoneticPronunciations":  obj{},
		"Publisher":               obj{"Imprint": "", "Name": b.Publisher},
		"RevisionId":              b.UUID,
		"Title":                   b.Title,
		"WorkId":                  b.UUID,
	}
	if b.Subtitle != "" {
		m["SubTitle"] = b.Subtitle
	}
	if d := pubDate(b.PublishedDate); d != "" {
		m["PublicationDate"] = d
	}
	if b.ISBN != "" {
		m["Isbn"] = b.ISBN
	}
	names := []string{}
	roles := []obj{}
	for _, a := range b.Authors {
		names = append(names, a.Name)
		roles = append(roles, obj{"Name": a.Name})
	}
	m["Contributors"] = names
	m["ContributorRoles"] = roles
	if b.Series != "" {
		idx := 1.0
		if b.SeriesIndex.Valid {
			idx = b.SeriesIndex.Float64
		}
		m["Series"] = obj{
			"Name":        b.Series,
			"Number":      strconv.FormatFloat(idx, 'f', -1, 64),
			"NumberFloat": idx,
			"Id":          uuid.NewSHA1(uuid.NameSpaceURL, []byte("bookserver:series:"+b.Series)).String(),
		}
	}
	return m
}

func pubDate(d string) string {
	switch len(d) {
	case 4:
		d += "-01-01"
	case 7:
		d += "-01"
	}
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return ""
	}
	return ts(t)
}

// ---- reading state ----

// koboReading is a book's reading state the Kobo way.
type koboReading struct {
	Status          string // ReadyToRead | Reading | Finished
	ProgressPercent *float64
	ContentPercent  *float64
	Location        json.RawMessage
	SpentMinutes    *int64
	RemainMinutes   *int64
	TimesStarted    int64
	LastModified    time.Time
	Device          int64           // the Kobo that reported last, and whose SpentMinutes these are; 0: none
	Source          int64           // whose place it is: a Kobo or webKey; 0: nobody's
	Seed            sql.NullFloat64 // the library's progress seed (see progressSeed), read along with a stored state
}

func statusFor(libStatus string) string {
	switch libStatus {
	case "reading":
		return "Reading"
	case "read":
		return "Finished"
	}
	return "ReadyToRead"
}

func readingStateJSON(b *store.BookMeta, r koboReading) obj {
	lm := ts(r.LastModified)
	status := obj{"LastModified": lm, "Status": r.Status, "TimesStartedReading": r.TimesStarted}
	bookmark := obj{"LastModified": lm}
	if r.ProgressPercent != nil {
		bookmark["ProgressPercent"] = *r.ProgressPercent
	}
	if r.ContentPercent != nil {
		bookmark["ContentSourceProgressPercent"] = *r.ContentPercent
	}
	if len(r.Location) > 0 && string(r.Location) != "null" {
		bookmark["Location"] = r.Location
	}
	stats := obj{"LastModified": lm}
	if r.SpentMinutes != nil {
		stats["SpentReadingMinutes"] = *r.SpentMinutes
	}
	if r.RemainMinutes != nil {
		stats["RemainingTimeMinutes"] = *r.RemainMinutes
	}
	return obj{
		"EntitlementId":     b.UUID,
		"Created":           ts(b.AddedAt),
		"LastModified":      lm,
		"PriorityTimestamp": lm,
		"StatusInfo":        status,
		"Statistics":        stats,
		"CurrentBookmark":   bookmark,
	}
}

// ---- collections ----

// tagID is the Kobo id of a shelf's collection.
func tagID(shelfID int64) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("bookserver:shelf:"+strconv.FormatInt(shelfID, 10))).String()
}

// tagFormat is part of a collection's version. Raise it when tagJSON changes
// what a Kobo makes of a collection, so that every one is sent again.
// 2: items are "ProductRevisionTagItem"; a Kobo leaves out items of any other
// type, so collections sent before (as "ProductRevisionTag") stayed empty.
const tagFormat = 2

func tagJSON(id, name string, created, modified time.Time, bookUUIDs []string) obj {
	items := make([]obj, len(bookUUIDs))
	for i, u := range bookUUIDs {
		items[i] = obj{"RevisionId": u, "Type": "ProductRevisionTagItem"}
	}
	return obj{"Tag": obj{
		"Created": ts(created), "Id": id, "Items": items,
		"LastModified": ts(modified), "Name": name, "Type": "UserTag",
	}}
}
