// Package epub reads the metadata and cover of EPUB 2 and EPUB 3 files.
//
// It is deliberately lenient: real-world EPUBs often get namespaces, ids or
// refinements slightly wrong, so elements and attributes are matched by
// their local names and every field is optional.
package epub

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"strconv"
	"strings"
)

// Limits that keep a broken or hostile file from eating the Pi's memory.
const (
	maxXMLSize   = 8 << 20  // container.xml, OPF, cover page
	maxCoverSize = 40 << 20 // cover image bytes
)

var ErrNotEPUB = errors.New("not an EPUB file")

// Metadata is what the package document says about the book. Every field
// may be empty.
type Metadata struct {
	Title       string
	Subtitle    string
	SortTitle   string // only when the file carries one (calibre:title_sort)
	Authors     []Author
	Series      string
	SeriesIndex *float64
	ISBN        string // normalised ISBN-13 (or ISBN-10 when it cannot convert)
	Description string // as found; may contain HTML
	Language    string // lower case, e.g. "en", "de-at"
	Publisher   string
	Date        string // YYYY, YYYY-MM or YYYY-MM-DD
	Subjects    []string
	Version     string // package version, "2.0" or "3.0"
}

type Author struct {
	Name   string
	FileAs string // sort name from the file, e.g. "Le Guin, Ursula K."; may be empty
}

// Book is an open EPUB. Close it when done.
type Book struct {
	Metadata Metadata

	zr      *Zip
	files   map[string]*zip.File
	opfPath string
	opfDir  string
	cover   string // path inside the zip; "" = none found
	coverMT string
	spine   []string          // reading order, zip paths (see text.go)
	toc     map[string]string // zip path -> first table-of-contents label
	entries []TOCEntry        // the whole table of contents, as listed

	// For showing the book (manifest.go, fonts.go).
	mediaTypes  map[string]string // zip path -> declared media type
	navPath     string
	ncxPath     string
	uniqueID    string
	identifiers []string
	scrambled   map[string]scramble
}

// Open reads an EPUB's package document. A file that is no EPUB gives an
// ErrNotEPUB, and one that could not be read a ReadError as well.
func Open(name string) (*Book, error) {
	zr, err := OpenZip(name)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotEPUB, err)
	}
	b := &Book{zr: zr, files: map[string]*zip.File{}}
	for _, f := range zr.File {
		b.files[f.Name] = f
	}
	if err := b.load(); err != nil {
		zr.Close()
		if failed := zr.ReadErr(); failed != nil {
			err = fmt.Errorf("%w: %w", ErrNotEPUB, failed)
		}
		return nil, err
	}
	return b, nil
}

func (b *Book) Close() error { return b.zr.Close() }

// ReadErr is the ReadError met so far, or nil: what the book seemed to lack
// may be there.
func (b *Book) ReadErr() error { return b.zr.ReadErr() }

// HasCover reports whether a cover image was found.
func (b *Book) HasCover() bool { return b.cover != "" }

// Cover returns the raw cover image and its media type as declared in the
// manifest (it may be wrong; decode by content).
func (b *Book) Cover() ([]byte, string, error) {
	if b.cover == "" {
		return nil, "", errors.New("no cover")
	}
	data, err := b.read(b.cover, maxCoverSize)
	return data, b.coverMT, err
}

func (b *Book) read(name string, limit int64) ([]byte, error) {
	f := b.files[name]
	if f == nil {
		// Some zips differ in case or use encoded names.
		for n, zf := range b.files {
			if strings.EqualFold(n, name) {
				f = zf
				break
			}
		}
	}
	if f == nil {
		return nil, fmt.Errorf("%s: missing from the EPUB", name)
	}
	if f.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("%s: too large (%d bytes)", name, f.UncompressedSize64)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s: too large", name)
	}
	return data, nil
}

func (b *Book) load() error {
	cdata, err := b.read("META-INF/container.xml", maxXMLSize)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotEPUB, err)
	}
	container, err := parseXML(cdata)
	if err != nil {
		return fmt.Errorf("%w: container.xml: %v", ErrNotEPUB, err)
	}
	opfPath := ""
	for _, rf := range container.findAll("rootfile") {
		mt := rf.attr("media-type")
		if mt == "" || mt == "application/oebps-package+xml" {
			opfPath = rf.attr("full-path")
			break
		}
	}
	if opfPath == "" {
		return fmt.Errorf("%w: no package document", ErrNotEPUB)
	}
	odata, err := b.read(opfPath, maxXMLSize)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotEPUB, err)
	}
	pkg, err := parseXML(odata)
	if err != nil {
		return fmt.Errorf("%w: package document: %v", ErrNotEPUB, err)
	}
	if pkg.name != "package" {
		return fmt.Errorf("%w: package document has no <package>", ErrNotEPUB)
	}
	b.opfPath = opfPath
	b.opfDir = path.Dir(opfPath)
	if b.opfDir == "." {
		b.opfDir = ""
	}
	b.Metadata = readMetadata(pkg)
	b.findCover(pkg)
	b.readSpine(pkg)
	b.readManifest(pkg)
	b.readEncryption()
	return nil
}

// resolve turns an href relative to the package document into a zip path.
func (b *Book) resolve(base, href string) string {
	if i := strings.IndexAny(href, "#?"); i >= 0 {
		href = href[:i]
	}
	if u, err := url.PathUnescape(href); err == nil {
		href = u
	}
	if strings.HasPrefix(href, "/") {
		return strings.TrimPrefix(path.Clean(href), "/")
	}
	return strings.TrimPrefix(path.Clean(path.Join(base, href)), "/")
}

// ---- metadata ----

func readMetadata(pkg *node) Metadata {
	md := Metadata{Version: pkg.attr("version")}
	meta := pkg.child("metadata")
	if meta == nil {
		return md
	}

	// EPUB 3 refinements: <meta refines="#id" property="...">value</meta>
	refines := map[string]map[string]string{}
	// EPUB 2 / Calibre: <meta name="..." content="..."/>
	named := map[string]string{}
	var collections []*node
	for _, m := range meta.findAll("meta") {
		if n := m.attr("name"); n != "" {
			if _, seen := named[n]; !seen {
				named[n] = strings.TrimSpace(m.attr("content"))
			}
			continue
		}
		prop := m.attr("property")
		if ref := strings.TrimPrefix(m.attr("refines"), "#"); ref != "" && prop != "" {
			if refines[ref] == nil {
				refines[ref] = map[string]string{}
			}
			if _, seen := refines[ref][prop]; !seen {
				refines[ref][prop] = m.text()
			}
			continue
		}
		if prop == "belongs-to-collection" {
			collections = append(collections, m)
		}
	}
	ref := func(n *node, prop string) string {
		if id := n.attr("id"); id != "" {
			return refines[id][prop]
		}
		return ""
	}

	// Title and subtitle.
	titles := meta.findAll("title")
	for _, t := range titles {
		v := t.text()
		if v == "" {
			continue
		}
		switch ref(t, "title-type") {
		case "subtitle":
			if md.Subtitle == "" {
				md.Subtitle = v
			}
		case "main", "":
			if md.Title == "" {
				md.Title = v
			}
		}
	}
	if md.Title == "" && len(titles) > 0 {
		md.Title = titles[0].text()
	}
	md.SortTitle = named["calibre:title_sort"]

	// Authors: creators with role "aut" (or no role at all).
	var any []Author
	for _, c := range meta.findAll("creator") {
		name := collapse(c.text())
		if name == "" {
			continue
		}
		a := Author{Name: name, FileAs: firstNonEmpty(c.attr("file-as"), ref(c, "file-as"))}
		any = append(any, a)
		role := strings.ToLower(firstNonEmpty(c.attr("role"), ref(c, "role")))
		if role == "" || role == "aut" {
			md.Authors = appendAuthor(md.Authors, a)
		}
	}
	if len(md.Authors) == 0 && len(any) > 0 {
		md.Authors = []Author{any[0]}
	}

	// Series: Calibre's metas first (most common), then EPUB 3 collections.
	if s := named["calibre:series"]; s != "" {
		md.Series = collapse(s)
		md.SeriesIndex = parseIndex(named["calibre:series_index"])
	}
	if md.Series == "" {
		for _, c := range collections {
			ct := ref(c, "collection-type")
			if ct != "" && ct != "series" {
				continue
			}
			if v := collapse(c.text()); v != "" {
				md.Series = v
				md.SeriesIndex = parseIndex(ref(c, "group-position"))
				break
			}
		}
	}

	// ISBN from any identifier that is one.
	for _, id := range meta.findAll("identifier") {
		scheme := strings.ToLower(firstNonEmpty(id.attr("scheme"), ref(id, "identifier-type")))
		if scheme != "" && scheme != "isbn" && scheme != "15" && scheme != "02" {
			continue // goodreads, amazon, uuid, ... never an ISBN
		}
		if isbn := NormalizeISBN(id.text(), scheme == "isbn" || scheme == "15" || scheme == "02"); isbn != "" {
			if md.ISBN == "" || (len(md.ISBN) == 10 && len(isbn) == 13) {
				md.ISBN = isbn
			}
		}
	}

	if d := meta.child("description"); d != nil {
		md.Description = strings.TrimSpace(d.text())
	}
	for _, l := range meta.findAll("language") {
		if v := strings.ToLower(strings.TrimSpace(l.text())); v != "" && v != "und" {
			md.Language = strings.ReplaceAll(v, "_", "-")
			break
		}
	}
	if p := meta.child("publisher"); p != nil {
		md.Publisher = collapse(p.text())
	}
	for _, d := range meta.findAll("date") {
		ev := strings.ToLower(d.attr("event"))
		if ev != "" && ev != "publication" && ev != "original-publication" && ev != "issued" {
			continue
		}
		if v := NormalizeDate(d.text()); v != "" {
			md.Date = v
			break
		}
	}
	seen := map[string]bool{}
	for _, s := range meta.findAll("subject") {
		v := collapse(s.text())
		k := strings.ToLower(v)
		if v == "" || seen[k] || len(v) > 100 {
			continue
		}
		seen[k] = true
		md.Subjects = append(md.Subjects, v)
	}
	return md
}

func appendAuthor(list []Author, a Author) []Author {
	for _, x := range list {
		if strings.EqualFold(x.Name, a.Name) {
			return list
		}
	}
	return append(list, a)
}

func parseIndex(s string) *float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 || f > 100000 {
		return nil
	}
	return &f
}

// NormalizeDate turns "2004-05-01T00:00:00+00:00", "2004-05" or "2004" into
// YYYY[-MM[-DD]]. Unknown or placeholder dates (Calibre writes year 101)
// give "".
func NormalizeDate(s string) string {
	s = strings.TrimSpace(s)
	if len(s) < 4 {
		return ""
	}
	y, err := strconv.Atoi(s[:4])
	if err != nil || y < 1000 || y > 2999 {
		return ""
	}
	out := s[:4]
	rest := s[4:]
	for _, max := range []int{12, 31} {
		if len(rest) < 3 || rest[0] != '-' {
			break
		}
		n, err := strconv.Atoi(rest[1:3])
		if err != nil || n < 1 || n > max {
			break
		}
		out += rest[:3]
		rest = rest[3:]
	}
	return out
}

// NormalizeISBN returns s as an ISBN-13 if it is a valid ISBN-10 or ISBN-13
// (with or without "urn:isbn:", hyphens or spaces), checking the check
// digit. trusted=true is for identifiers marked as ISBN. A bare 10-digit number is only taken when trusted, because other
// ids (Goodreads, ...) pass the ISBN-10 check by chance too often.
func NormalizeISBN(s string, trusted bool) string {
	s = strings.TrimSpace(strings.ToLower(s))
	for _, p := range []string{"urn:isbn:", "isbn:", "isbn"} {
		if strings.HasPrefix(s, p) {
			s = s[len(p):]
			trusted = true
			break
		}
	}
	var digits []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			digits = append(digits, c)
		case c == 'x' && len(digits) == 9:
			digits = append(digits, 'X')
		case c == '-' || c == ' ':
		default:
			return ""
		}
	}
	switch len(digits) {
	case 13:
		if (string(digits[:3]) == "978" || string(digits[:3]) == "979") && isbn13Valid(digits) {
			return string(digits)
		}
	case 10:
		if trusted && isbn10Valid(digits) {
			return isbn10To13(digits)
		}
	}
	return ""
}

func isbn13Valid(d []byte) bool {
	sum := 0
	for i := 0; i < 13; i++ {
		n := int(d[i] - '0')
		if i%2 == 1 {
			n *= 3
		}
		sum += n
	}
	return sum%10 == 0
}

func isbn10Valid(d []byte) bool {
	sum := 0
	for i := 0; i < 10; i++ {
		n := int(d[i] - '0')
		if d[i] == 'X' {
			if i != 9 {
				return false
			}
			n = 10
		}
		sum += n * (10 - i)
	}
	return sum%11 == 0
}

func isbn10To13(d []byte) string {
	b := append([]byte("978"), d[:9]...)
	sum := 0
	for i, c := range b {
		n := int(c - '0')
		if i%2 == 1 {
			n *= 3
		}
		sum += n
	}
	return string(b) + strconv.Itoa((10-sum%10)%10)
}

// ---- cover ----

func (b *Book) findCover(pkg *node) {
	manifest := pkg.child("manifest")
	if manifest == nil {
		return
	}
	type item struct{ id, href, mt, props string }
	var items []item
	byID := map[string]item{}
	for _, it := range manifest.findAll("item") {
		i := item{id: it.attr("id"), href: it.attr("href"), mt: strings.ToLower(it.attr("media-type")), props: it.attr("properties")}
		items = append(items, i)
		byID[i.id] = i
	}
	isImage := func(i item) bool {
		if strings.HasPrefix(i.mt, "image/") && i.mt != "image/svg+xml" {
			return true
		}
		ext := strings.ToLower(path.Ext(i.href))
		return ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".gif" || ext == ".webp"
	}
	use := func(i item) bool {
		if i.href == "" || !isImage(i) {
			return false
		}
		p := b.resolve(b.opfDir, i.href)
		if b.files[p] == nil {
			return false
		}
		b.cover, b.coverMT = p, i.mt
		return true
	}

	// 1. EPUB 3: properties="cover-image".
	for _, i := range items {
		if hasWord(i.props, "cover-image") && use(i) {
			return
		}
	}
	// 2. EPUB 2: <meta name="cover" content="item-id"> (sometimes an href).
	if meta := pkg.child("metadata"); meta != nil {
		for _, m := range meta.findAll("meta") {
			if m.attr("name") != "cover" {
				continue
			}
			c := m.attr("content")
			if i, ok := byID[c]; ok && use(i) {
				return
			}
			for _, i := range items {
				if i.href == c && use(i) {
					return
				}
			}
		}
	}
	// 3. Guide reference to the cover (an image, or a page showing one).
	if guide := pkg.child("guide"); guide != nil {
		for _, r := range guide.findAll("reference") {
			if !strings.EqualFold(r.attr("type"), "cover") {
				continue
			}
			if b.coverFromPage(b.resolve(b.opfDir, r.attr("href"))) {
				return
			}
		}
	}
	// 4. An image whose id or file name says "cover".
	for _, i := range items {
		if (strings.Contains(strings.ToLower(i.id), "cover") || strings.Contains(strings.ToLower(path.Base(i.href)), "cover")) && use(i) {
			return
		}
	}
	// 5. A manifest page whose id or name says "cover" and shows an image.
	for _, i := range items {
		if strings.Contains(i.mt, "html") &&
			(strings.Contains(strings.ToLower(i.id), "cover") || strings.Contains(strings.ToLower(path.Base(i.href)), "cover")) &&
			b.coverFromPage(b.resolve(b.opfDir, i.href)) {
			return
		}
	}
}

// coverFromPage uses p itself if it is an image, otherwise the first image
// an (X)HTML page shows (<img src> or SVG <image href>).
func (b *Book) coverFromPage(p string) bool {
	if p == "" || b.files[p] == nil {
		return false
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		b.cover, b.coverMT = p, ""
		return true
	}
	data, err := b.read(p, maxXMLSize)
	if err != nil {
		return false
	}
	doc, err := parseHTML(data)
	if err != nil {
		return false
	}
	var src string
	doc.walk(func(n *node) bool {
		switch n.name {
		case "img":
			src = n.attr("src")
		case "image":
			src = n.attr("href") // xlink:href and href share the local name
		}
		return src == ""
	})
	if src == "" {
		return false
	}
	img := b.resolve(path.Dir(p), src)
	if b.files[img] == nil {
		return false
	}
	b.cover, b.coverMT = img, ""
	return true
}

func hasWord(list, w string) bool {
	for _, f := range strings.Fields(list) {
		if f == w {
			return true
		}
	}
	return false
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

// IsZip reports whether the start of a file looks like a ZIP archive.
func IsZip(head []byte) bool { return bytes.HasPrefix(head, []byte("PK\x03\x04")) }
