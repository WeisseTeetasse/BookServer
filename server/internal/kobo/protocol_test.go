package kobo

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"bookserver/internal/store"
)

// asJSON is v as the Kobo reads it.
func asJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

var (
	t0 = time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC)
	t1 = time.Date(2026, 12, 2, 9, 45, 0, 0, time.UTC)
)

// testMeta is a converted book; mod changes it.
func testMeta(mod func(*store.BookMeta)) *store.BookMeta {
	b := &store.BookMeta{ID: 1, UUID: "0b9f6c1e-0000-4000-8000-000000000001", Title: "Title", AddedAt: t0, UpdatedAt: t1, CoverVersion: 1,
		Authors: []store.MetaAuthor{{Name: "A. Writer", SortName: "Writer, A."}, {Name: "B. Writer", SortName: "Writer, B."}},
		Files: map[string]store.MetaFile{
			"epub":  {Path: "books/x/b.epub", Size: 100, SHA256: "e1"},
			"kepub": {Path: "books/x/b.kepub.epub", Size: 120, SHA256: "k1"},
		},
		Kepub:   &store.KepubStatus{SourceSHA256: "e1", MetaHash: "m", Converter: "c"},
		Reading: store.Reading{Status: "want"},
	}
	if mod != nil {
		mod(b)
	}
	return b
}

// The sync token carries the Kobo store's own token and the answer's receipt,
// round trip. One from before receipts has none. A header that is no token of
// the server's is the store's when it looks like one, else nothing.
func TestSyncToken(t *testing.T) {
	for _, store := range []string{"", "store-token", "eyJhbGciOi.+/=="} {
		for _, receipt := range []*int64{nil, ptrTo(int64(1)), ptrTo(int64(1 << 40))} {
			s := syncToken{Store: store, Receipt: receipt}.String()
			if !strings.HasPrefix(s, tokenPrefix) {
				t.Errorf("%q: token %q", store, s)
			}
			got := parseToken(s)
			if !got.ours || got.Store != store || (got.Receipt == nil) != (receipt == nil) || receipt != nil && *got.Receipt != *receipt {
				t.Errorf("round trip %q %v -> %q -> %+v", store, receipt, s, got)
			}
		}
	}
	// Exactly what the server gave out before receipts.
	if got := parseToken("BS1.eyJzdG9yZSI6InMifQ"); !got.ours || got.Store != "s" || got.Receipt != nil {
		t.Errorf("token from before receipts: %+v", got)
	}
	if got := parseToken("BS1." + "e30"); !got.ours || got.Store != "" || got.Receipt != nil {
		t.Errorf("token from before receipts, no store token: %+v", got)
	}
	enc := func(s string) string { return tokenPrefix + base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for _, bad := range []string{"", "garbage", "BS1.", "BS1.!!!", "store-token-from-before",
		enc(`{"store":"s","r":0}`), enc(`{"store":"s","r":-1}`), enc(`{"store":"s","r":1e30}`), enc(`{"store":"s","r":"1"}`)} {
		if got := parseToken(bad); got.ours || got.Store != "" || got.Receipt != nil {
			t.Errorf("parseToken(%q) = %+v", bad, got)
		}
	}
	if got := parseToken("eyJhbGciOi.store"); got.ours || got.Store != "eyJhbGciOi.store" || got.Receipt != nil {
		t.Errorf("store token: %+v", got)
	}
}

// Kobo timestamps are UTC with a Z; the Kobo's own may have fractions of a
// second or an offset (protocol.go ts/parseTS).
func TestTimestamps(t *testing.T) {
	if got := ts(time.Date(2026, 12, 15, 12, 0, 1, 500, time.FixedZone("CET", 3600))); got != "2026-12-15T11:00:01Z" {
		t.Errorf("ts = %q", got)
	}
	want := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for _, s := range []string{"2026-12-15T10:00:00Z", "2026-12-15T12:00:00+02:00", "2026-12-15T10:00:00.0000000Z"} {
		got, ok := parseTS(s)
		if !ok || !got.Equal(want) || got.Location() != time.UTC {
			t.Errorf("parseTS(%q) = %v %v", s, got, ok)
		}
	}
	if got, ok := parseTS("2026-12-15T10:00:00.1234567Z"); !ok || got.Nanosecond() != 123456700 {
		t.Errorf("seven-digit fraction: %v %v", got, ok)
	}
	for _, s := range []string{"", "yesterday", "2026-12-15", "15/12/2026 10:00"} {
		if _, ok := parseTS(s); ok {
			t.Errorf("parseTS(%q) accepted", s)
		}
	}
}

// The library's statuses as the Kobo's three: want -> ReadyToRead,
// reading -> Reading, read -> Finished (architecture.md reading state rules).
func TestStatusFor(t *testing.T) {
	for in, want := range map[string]string{"want": "ReadyToRead", "reading": "Reading", "read": "Finished", "": "ReadyToRead", "dnf": "ReadyToRead"} {
		if got := statusFor(in); got != want {
			t.Errorf("statusFor(%q) = %q, want %q", in, got, want)
		}
	}
}

// A publication date of YYYY, YYYY-MM or YYYY-MM-DD becomes a Kobo
// timestamp; anything else is left out (store.BookMeta PublishedDate doc).
func TestPubDate(t *testing.T) {
	for in, want := range map[string]string{
		"1969": "1969-01-01T00:00:00Z", "1969-03": "1969-03-01T00:00:00Z", "1969-03-15": "1969-03-15T00:00:00Z",
		"": "", "March 1969": "", "1969-13": "", "1969-02-30": "",
	} {
		if got := pubDate(in); got != want {
			t.Errorf("pubDate(%q) = %q, want %q", in, got, want)
		}
	}
}

// bookVersion changes whenever what the Kobo shows or downloads changes,
// and only then (protocol.go bookVersion doc).
func TestBookVersion(t *testing.T) {
	base := bookVersion(testMeta(nil))
	if bookVersion(testMeta(nil)) != base {
		t.Fatal("not stable")
	}
	for name, c := range map[string]struct {
		mod     func(*store.BookMeta)
		changes bool
	}{
		"title":            {func(b *store.BookMeta) { b.Title = "Other" }, true},
		"subtitle":         {func(b *store.BookMeta) { b.Subtitle = "A Novel" }, true},
		"authors":          {func(b *store.BookMeta) { b.Authors = b.Authors[:1] }, true},
		"series":           {func(b *store.BookMeta) { b.Series = "Saga" }, true},
		"series index":     {func(b *store.BookMeta) { b.SeriesIndex = sql.NullFloat64{Float64: 2, Valid: true} }, true},
		"description":      {func(b *store.BookMeta) { b.Description = "<p>New.</p>" }, true},
		"language":         {func(b *store.BookMeta) { b.Language = "de" }, true},
		"publisher":        {func(b *store.BookMeta) { b.Publisher = "Press" }, true},
		"date":             {func(b *store.BookMeta) { b.PublishedDate = "2001" }, true},
		"isbn":             {func(b *store.BookMeta) { b.ISBN = "9780306406157" }, true},
		"cover":            {func(b *store.BookMeta) { b.CoverVersion = 2 }, true},
		"new KEPUB":        {func(b *store.BookMeta) { b.Files["kepub"] = store.MetaFile{Path: "p", Size: 1, SHA256: "k2"} }, true},
		"EPUB served":      {func(b *store.BookMeta) { delete(b.Files, "kepub"); b.Kepub.Error = "failed" }, true},
		"reading status":   {func(b *store.BookMeta) { b.Reading.Status = "read" }, false},
		"updated at":       {func(b *store.BookMeta) { b.UpdatedAt = t1.Add(time.Hour) }, false},
		"EPUB under KEPUB": {func(b *store.BookMeta) { b.Files["epub"] = store.MetaFile{Path: "p", Size: 1, SHA256: "e2"} }, false},
	} {
		if got := bookVersion(testMeta(c.mod)) != base; got != c.changes {
			t.Errorf("%s: version changed = %v, want %v", name, got, c.changes)
		}
	}
}

// The file a Kobo gets: the KEPUB when ready, the EPUB only when conversion
// failed, nothing while the KEPUB is being made (kobo.go rules, architecture.md kepub_status).
func TestServedFile(t *testing.T) {
	for name, c := range map[string]struct {
		mod    func(*store.BookMeta)
		format string
		ok     bool
	}{
		"kepub ready":       {nil, "kepub", true},
		"conversion failed": {func(b *store.BookMeta) { delete(b.Files, "kepub"); b.Kepub.Error = "kepubify: bad" }, "epub", true},
		"being converted":   {func(b *store.BookMeta) { delete(b.Files, "kepub") }, "", false},
		"never converted":   {func(b *store.BookMeta) { delete(b.Files, "kepub"); b.Kepub = nil }, "", false},
	} {
		format, f, ok := servedFile(testMeta(c.mod))
		if format != c.format || ok != c.ok || (ok && f.SHA256 == "") {
			t.Errorf("%s: %q %+v %v", name, format, f, ok)
		}
	}
}

// Entitlements name the book by its uuid; a removed one says IsRemoved
// (protocol.go, kobo.go "a book deleted from the library is removed from the Kobo").
func TestEntitlements(t *testing.T) {
	b := testMeta(nil)
	en := asJSON(t, entitlement(b, false))
	for _, k := range []string{"Id", "CrossRevisionId", "RevisionId"} {
		if en[k] != b.UUID {
			t.Errorf("%s = %v", k, en[k])
		}
	}
	if en["IsRemoved"] != false || en["Created"] != ts(t0) || en["LastModified"] != ts(t1) || en["Status"] != "Active" {
		t.Errorf("entitlement: %v", en)
	}
	if asJSON(t, entitlement(b, true))["IsRemoved"] != true {
		t.Error("removed entitlement not removed")
	}
	rm := asJSON(t, removedEntitlement("gone-uuid"))
	if rm["Id"] != "gone-uuid" || rm["RevisionId"] != "gone-uuid" || rm["IsRemoved"] != true {
		t.Errorf("removed: %v", rm)
	}
}

// Book metadata the Kobo shows: title, authors, series (number 1 when the
// index is unknown), language as its primary subtag ("en" when unknown),
// ISBN, subtitle, date, publisher and the download of the served file (protocol.go metadata).
func TestMetadata(t *testing.T) {
	const base = "http://kobo.test:8200/kobo-sync/tok"
	b := testMeta(nil)
	m := asJSON(t, metadata(b, base, "cover-id"))
	for _, k := range []string{"CrossRevisionId", "EntitlementId", "RevisionId", "WorkId"} {
		if m[k] != b.UUID {
			t.Errorf("%s = %v", k, m[k])
		}
	}
	if m["CoverImageId"] != "cover-id" {
		t.Errorf("CoverImageId = %v", m["CoverImageId"])
	}
	if m["Title"] != "Title" || m["Language"] != "en" || get(m, "Publisher", "Name") != "" {
		t.Errorf("metadata: %v", m)
	}
	if names, _ := m["Contributors"].([]any); len(names) != 2 || names[0] != "A. Writer" || names[1] != "B. Writer" {
		t.Errorf("contributors: %v", m["Contributors"])
	}
	if roles, _ := m["ContributorRoles"].([]any); len(roles) != 2 || get(roles[1], "Name") != "B. Writer" {
		t.Errorf("roles: %v", m["ContributorRoles"])
	}
	for _, k := range []string{"Series", "Isbn", "SubTitle", "PublicationDate"} {
		if _, has := m[k]; has {
			t.Errorf("%s present without a value: %v", k, m[k])
		}
	}
	urls, _ := m["DownloadUrls"].([]any)
	if len(urls) != 1 || get(urls[0], "Format") != "KEPUB" || get(urls[0], "Size") != 120.0 || get(urls[0], "Url") != base+"/download/"+b.UUID+"/kepub" {
		t.Errorf("downloads: %v", urls)
	}

	for in, want := range map[string]string{"en-GB": "en", "de_AT": "de", "fr": "fr", "pt-BR": "pt", "": "en"} {
		if got := asJSON(t, metadata(testMeta(func(b *store.BookMeta) { b.Language = in }), base, ""))["Language"]; got != want {
			t.Errorf("language %q -> %v, want %s", in, got, want)
		}
	}

	full := asJSON(t, metadata(testMeta(func(b *store.BookMeta) {
		b.Series, b.SeriesIndex = "Earthsea", sql.NullFloat64{Float64: 2.5, Valid: true}
		b.ISBN, b.Subtitle, b.PublishedDate, b.Publisher = "9780306406157", "A Novel", "1969-03", "Press"
	}), base, ""))
	if get(full, "Series", "Name") != "Earthsea" || get(full, "Series", "Number") != "2.5" || get(full, "Series", "NumberFloat") != 2.5 ||
		full["Isbn"] != "9780306406157" || full["SubTitle"] != "A Novel" || full["PublicationDate"] != "1969-03-01T00:00:00Z" ||
		get(full, "Publisher", "Name") != "Press" {
		t.Errorf("full metadata: %v", full)
	}
	noIndex := asJSON(t, metadata(testMeta(func(b *store.BookMeta) { b.Series = "Earthsea" }), base, ""))
	if get(noIndex, "Series", "Number") != "1" || get(noIndex, "Series", "NumberFloat") != 1.0 {
		t.Errorf("series without index: %v", noIndex["Series"])
	}
	// One series, one id, so the Kobo groups its books.
	other := asJSON(t, metadata(testMeta(func(b *store.BookMeta) { b.Series = "Hainish" }), base, ""))
	if get(full, "Series", "Id") != get(noIndex, "Series", "Id") || get(full, "Series", "Id") == get(other, "Series", "Id") {
		t.Errorf("series ids: %v %v %v", get(full, "Series", "Id"), get(noIndex, "Series", "Id"), get(other, "Series", "Id"))
	}

	epub := asJSON(t, metadata(testMeta(func(b *store.BookMeta) { delete(b.Files, "kepub"); b.Kepub.Error = "bad" }), base, ""))
	urls, _ = epub["DownloadUrls"].([]any)
	if len(urls) != 2 || get(urls[0], "Format") != "EPUB3" || get(urls[1], "Format") != "EPUB" ||
		get(urls[0], "Url") != base+"/download/"+b.UUID+"/epub" || get(urls[1], "Size") != 100.0 {
		t.Errorf("EPUB downloads: %v", urls)
	}
}

// A book's reading state as the Kobo has it: status, position and
// statistics, missing values left out (protocol.go readingStateJSON).
func TestReadingStateJSON(t *testing.T) {
	b := testMeta(nil)
	lm := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	s := asJSON(t, readingStateJSON(b, koboReading{Status: "Reading", ProgressPercent: ptr(42.0), ContentPercent: ptr(10.0),
		Location: json.RawMessage(`{"Value":"kobo.1.1","Type":"KoboSpan"}`), SpentMinutes: ptr(int64(5)), RemainMinutes: ptr(int64(60)),
		TimesStarted: 2, LastModified: lm}))
	if s["EntitlementId"] != b.UUID || s["LastModified"] != ts(lm) || s["Created"] != ts(t0) ||
		get(s, "StatusInfo", "Status") != "Reading" || get(s, "StatusInfo", "TimesStartedReading") != 2.0 ||
		get(s, "CurrentBookmark", "ProgressPercent") != 42.0 || get(s, "CurrentBookmark", "ContentSourceProgressPercent") != 10.0 ||
		get(s, "CurrentBookmark", "Location", "Value") != "kobo.1.1" ||
		get(s, "Statistics", "SpentReadingMinutes") != 5.0 || get(s, "Statistics", "RemainingTimeMinutes") != 60.0 {
		t.Errorf("reading state: %v", s)
	}
	empty := asJSON(t, readingStateJSON(b, koboReading{Status: "ReadyToRead", Location: json.RawMessage("null"), LastModified: lm}))
	for _, k := range []string{"ProgressPercent", "ContentSourceProgressPercent", "Location"} {
		if _, has := get(empty, "CurrentBookmark").(map[string]any)[k]; has {
			t.Errorf("empty state has %s: %v", k, empty)
		}
	}
}

// The state a book starts with on a Kobo: what a Kobo last reported when it
// agrees with the library, else the library's status and progress (sync.go
// seedReading doc; architecture.md "a new Kobo starts where the last one was").
func TestSeedReading(t *testing.T) {
	upd := sql.NullTime{Time: t1, Valid: true}
	lib := func(status string, progress float64) *store.BookMeta {
		return testMeta(func(b *store.BookMeta) {
			b.Reading = store.Reading{Status: status, UpdatedAt: upd}
			if progress > 0 {
				b.Reading.Progress = sql.NullFloat64{Float64: progress, Valid: true}
			}
		})
	}
	koboR := &koboReading{Status: "Reading", ProgressPercent: ptr(37.0), Location: json.RawMessage(`{"Value":"kobo.9.9"}`), TimesStarted: 4, LastModified: t0}

	r := seedReading(lib("reading", 0.25), nil)
	if r.Status != "Reading" || r.ProgressPercent == nil || *r.ProgressPercent != 25 || r.TimesStarted != 1 || !r.LastModified.Equal(t1) {
		t.Errorf("library reading: %+v", r)
	}
	r = seedReading(lib("read", 0), nil)
	if r.Status != "Finished" || r.ProgressPercent == nil || *r.ProgressPercent != 100 || r.TimesStarted < 1 {
		t.Errorf("library read: %+v", r)
	}
	r = seedReading(lib("want", 0), nil)
	if r.Status != "ReadyToRead" || r.ProgressPercent != nil || r.TimesStarted != 0 {
		t.Errorf("library want: %+v", r)
	}
	r = seedReading(lib("reading", 0.37), koboR)
	if r.Status != "Reading" || string(r.Location) != `{"Value":"kobo.9.9"}` || r.TimesStarted != 4 {
		t.Errorf("Kobo position: %+v", r)
	}
	// Read elsewhere after the Kobo's report: Finished, not the old position.
	r = seedReading(lib("read", 0), koboR)
	if r.Status != "Finished" || *r.ProgressPercent != 100 || r.Location != nil || r.TimesStarted != 4 {
		t.Errorf("read since the Kobo's report: %+v", r)
	}
}

// Collections: one stable id per shelf; items name books by uuid (protocol.go tagID, tagJSON).
func TestTags(t *testing.T) {
	if tagID(1) != tagID(1) || tagID(1) == tagID(2) {
		t.Fatal("tag ids not stable and distinct")
	}
	if _, err := uuid.Parse(tagID(7)); err != nil {
		t.Fatalf("tag id %q: %v", tagID(7), err)
	}
	tag := asJSON(t, tagJSON("tag-1", "Favourites", t0, t1, []string{"u1", "u2"}))
	if get(tag, "Tag", "Id") != "tag-1" || get(tag, "Tag", "Name") != "Favourites" || get(tag, "Tag", "Type") != "UserTag" ||
		get(tag, "Tag", "Created") != ts(t0) || get(tag, "Tag", "LastModified") != ts(t1) {
		t.Errorf("tag: %v", tag)
	}
	items, _ := get(tag, "Tag", "Items").([]any)
	if len(items) != 2 || get(items[1], "RevisionId") != "u2" || get(items[1], "Type") != "ProductRevisionTagItem" {
		t.Errorf("items: %v", items)
	}
	if items, ok := get(asJSON(t, tagJSON("t", "Empty", t0, t1, nil)), "Tag", "Items").([]any); !ok || len(items) != 0 {
		t.Errorf("an empty collection's items must be a list: %v", items)
	}
}

// The address every Kobo link starts with (handler.go baseURL). A real Kobo
// (firmware 4.38) sends its Host header without the port.
func TestBaseURL(t *testing.T) {
	for _, c := range []struct {
		name, public, host, localAddr string
		header                        map[string]string
		want                          string
	}{
		{name: "host with port", host: "kobo.test:8200", localAddr: "192.0.2.3:8200", want: "http://kobo.test:8200"},
		{name: "a mapped port in Host wins", host: "kobo.test:9000", localAddr: "192.0.2.3:8200", want: "http://kobo.test:9000"},
		{name: "real Kobo: no port", host: "192.0.2.3", localAddr: "192.0.2.3:9200", want: "http://192.0.2.3:9200"},
		{name: "no port, IPv6", host: "[2001:db8::3]", localAddr: "[2001:db8::3]:9200", want: "http://[2001:db8::3]:9200"},
		{name: "server on port 80", host: "192.0.2.3", localAddr: "192.0.2.3:80", want: "http://192.0.2.3"},
		{name: "proxy", host: "10.0.0.5:8200", localAddr: "10.0.0.5:8200",
			header: map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-Host": "books.example"}, want: "https://books.example"},
		{name: "proxy that keeps Host", host: "books.example", localAddr: "10.0.0.5:8200",
			header: map[string]string{"X-Forwarded-For": "192.0.2.7"}, want: "http://books.example"},
		{name: "public address set", public: "http://192.0.2.3:9200", host: "192.0.2.3", localAddr: "172.17.0.2:8200",
			header: map[string]string{"X-Forwarded-Host": "other.example"}, want: "http://192.0.2.3:9200"},
	} {
		r := httptest.NewRequest("GET", "/kobo-sync/tok/v1/library/sync", nil)
		r.Host = c.host
		for k, v := range c.header {
			r.Header.Set(k, v)
		}
		addr, err := net.ResolveTCPAddr("tcp", c.localAddr)
		if err != nil {
			t.Fatal(err)
		}
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, addr))
		s := &Service{PublicURL: c.public}
		if got := s.baseURL(r, "/kobo-sync/tok"); got != c.want+"/kobo-sync/tok" {
			t.Errorf("%s: %q, want %q", c.name, got, c.want+"/kobo-sync/tok")
		}
	}
}

func TestPublicURL(t *testing.T) {
	for in, want := range map[string]string{"": "", " http://192.0.2.3:9200/ ": "http://192.0.2.3:9200", "https://books.example": "https://books.example"} {
		if got, err := ParsePublicURL(in); err != nil || got != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"192.0.2.3:9200", "books.example", "ftp://x", "http://", "http://x/books", "http://u:p@x"} {
		if got, err := ParsePublicURL(in); err == nil {
			t.Errorf("%q was accepted as %q", in, got)
		}
	}
	s := &Service{PublicURL: "http://192.0.2.3:9200", ListenAddr: ":8200"}
	if eps := s.Endpoints("tok"); len(eps) != 1 || eps[0] != "http://192.0.2.3:9200"+Prefix+"tok" {
		t.Errorf("endpoints: %v", eps)
	}
}
