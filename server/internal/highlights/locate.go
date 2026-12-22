package highlights

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"bookserver/internal/epub"
)

// Where a Kobo annotation sits in a book, and its page number.
//
// The Kobo sends no page numbers (its pages depend on the font size). It
// sends the chapter file, the span the highlight starts in ("kobo.12.3", ids
// the KEPUB conversion put there) and how far into the chapter that is. From
// that the server works out the position in the whole book (by text length),
// and the page:
//
//  1. the printed page, when the book has a page list (EPUB 3 nav
//     page-list or the NCX pageList): the last page break before the quote;
//  2. otherwise an estimate: position × the book's page count;
//  3. otherwise none (UIs show the chapter and percent).
//
// The chapter is the last table-of-contents entry before the quote, so a
// chapter split over several files keeps its title in all of them.

// bookIndex is what locating needs from one book file.
type bookIndex struct {
	files  []string       // spine documents, zip paths
	start  map[string]int // text offset where each spine file starts
	length map[string]int // text length of each spine file
	ids    map[string]int // "file#id" -> text offset in the whole book
	total  int            // text length of the book
	pages  []pageMark     // printed page breaks, in book order

	chapters []pageMark // table of contents, in book order
}

// pageMark is where a printed page or a chapter starts.
type pageMark struct {
	pos   int
	label string
}

// Location is where an annotation is.
type Location struct {
	Position   *float64 // 0..1 through the book
	PageLabel  string
	PageSource string // print | estimate | ""
	Chapter    string // from the table of contents; "" = not known
}

// locate finds an annotation in a book. pageCount is the book's page count
// for estimates (0 = unknown).
func (ix *bookIndex) locate(chapterFile, startID string, startChar int, chapterProgress *float64, pageCount int) Location {
	var loc Location
	if ix == nil || ix.total == 0 {
		if chapterProgress == nil {
			return loc
		}
	}
	pos := -1
	file := ""
	if ix != nil {
		file = ix.match(chapterFile)
	}
	if file != "" {
		if off, ok := ix.ids[file+"#"+startID]; ok && startID != "" {
			pos = off + max(startChar, 0)
		} else if chapterProgress != nil {
			pos = ix.start[file] + int(float64(ix.length[file])*clamp01(*chapterProgress))
		} else {
			pos = ix.start[file]
		}
	}
	if pos >= 0 && ix.total > 0 {
		p := clamp01(float64(pos) / float64(ix.total))
		loc.Position = &p
	}
	if pos >= 0 {
		for _, m := range ix.chapters {
			if m.pos > pos {
				break
			}
			loc.Chapter = m.label
		}
	}
	if pos >= 0 && len(ix.pages) > 0 {
		label := ""
		for _, m := range ix.pages {
			if m.pos > pos {
				break
			}
			label = m.label
		}
		if label == "" {
			label = ix.pages[0].label // before the first marked page
		}
		loc.PageLabel, loc.PageSource = label, "print"
		return loc
	}
	if loc.Position != nil && pageCount > 0 {
		n := int(math.Ceil(*loc.Position * float64(pageCount)))
		loc.PageLabel, loc.PageSource = strconv.Itoa(min(max(n, 1), pageCount)), "estimate"
	}
	return loc
}

// match finds the spine file the Kobo means ("OEBPS/text/ch1.xhtml"); the
// Kobo's path is normally the zip path, but some write it without the
// folder.
func (ix *bookIndex) match(name string) string {
	name = strings.TrimPrefix(strings.SplitN(name, "#", 2)[0], "/")
	if name == "" {
		return ""
	}
	if _, ok := ix.start[name]; ok {
		return name
	}
	for _, f := range ix.files {
		if strings.HasSuffix(f, "/"+name) || strings.HasSuffix(name, "/"+f) || path.Base(f) == path.Base(name) {
			return f
		}
	}
	return ""
}

var htmlFile = regexp.MustCompile(`(?i)\.(?:x?html?|xml)(?:#.*)?$`)

// isFileName tells whether a chapter title is only the chapter's file name:
// a Kobo names the files its table of contents does not list that way.
func isFileName(title, file string) bool {
	return htmlFile.MatchString(title) || file != "" && (title == file || title == path.Base(file))
}

// chapterTitle is the title to show for an annotation in a chapter file: the
// Kobo's own, or the book's when the Kobo has none but a file name.
func (a KoboAnnotation) chapterTitle(file string, loc Location) string {
	for _, t := range []string{a.ChapterTitle, a.Location.Span.ChapterTitle} {
		if t = strings.TrimSpace(t); t != "" && !isFileName(t, file) {
			return t
		}
	}
	return loc.Chapter
}

func clamp01(f float64) float64 { return math.Min(math.Max(f, 0), 1) }

// spanID turns the Kobo's startPath ("span#kobo\.12\.3", or
// "OEBPS/ch.html#kobo.1.1" for bookmarks) into the element id.
func spanID(p string) string {
	if i := strings.LastIndex(p, "#"); i >= 0 {
		p = p[i+1:]
	}
	return strings.ReplaceAll(p, `\.`, ".")
}

// ---- reading a book ----

func indexBook(name string) (*bookIndex, error) {
	zr, err := zip.OpenReader(name)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	read := func(n string, limit int64) ([]byte, error) {
		f, ok := files[n]
		if !ok {
			return nil, errors.New("missing " + n)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, limit))
	}
	container, err := read("META-INF/container.xml", 1<<20)
	if err != nil {
		return nil, err
	}
	var c struct {
		Rootfiles []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := xml.Unmarshal(container, &c); err != nil || len(c.Rootfiles) == 0 {
		return nil, errors.New("no package document")
	}
	opfPath := c.Rootfiles[0].Path
	opfData, err := read(opfPath, 8<<20)
	if err != nil {
		return nil, err
	}
	var pkg struct {
		Items []struct {
			ID         string `xml:"id,attr"`
			Href       string `xml:"href,attr"`
			Properties string `xml:"properties,attr"`
			MediaType  string `xml:"media-type,attr"`
		} `xml:"manifest>item"`
		Spine struct {
			Toc   string `xml:"toc,attr"`
			Items []struct {
				IDRef string `xml:"idref,attr"`
			} `xml:"itemref"`
		} `xml:"spine"`
	}
	if err := xml.Unmarshal(opfData, &pkg); err != nil {
		return nil, err
	}
	base := path.Dir(opfPath)
	resolve := func(dir, href string) string {
		href = strings.SplitN(href, "#", 2)[0]
		if u, err := unescapePath(href); err == nil {
			href = u
		}
		if dir == "." || dir == "" {
			return path.Clean(href)
		}
		return path.Clean(path.Join(dir, href))
	}
	byID := map[string]string{}
	var navDoc, ncxDoc string
	for _, it := range pkg.Items {
		p := resolve(base, it.Href)
		byID[it.ID] = p
		if hasWord(it.Properties, "nav") {
			navDoc = p
		}
		if it.MediaType == "application/x-dtbncx+xml" {
			ncxDoc = p
		}
	}
	if pkg.Spine.Toc != "" && byID[pkg.Spine.Toc] != "" {
		ncxDoc = byID[pkg.Spine.Toc]
	}
	ix := &bookIndex{start: map[string]int{}, length: map[string]int{}, ids: map[string]int{}}
	seen := map[string]bool{}
	for _, ref := range pkg.Spine.Items {
		p := byID[ref.IDRef]
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		data, err := read(p, 32<<20)
		if err != nil {
			continue
		}
		ids, n := scanText(data)
		ix.files = append(ix.files, p)
		ix.start[p] = ix.total
		ix.length[p] = n
		for id, off := range ids {
			ix.ids[p+"#"+id] = ix.total + off
		}
		ix.total += n
	}
	// Printed pages.
	var targets []pageTarget
	if navDoc != "" {
		if data, err := read(navDoc, 8<<20); err == nil {
			targets = navPageList(data, path.Dir(navDoc), resolve)
		}
	}
	if len(targets) == 0 && ncxDoc != "" {
		if data, err := read(ncxDoc, 8<<20); err == nil {
			targets = ncxPageList(data, path.Dir(ncxDoc), resolve)
		}
	}
	for _, t := range targets {
		pos, ok := ix.ids[t.file+"#"+t.id]
		if !ok {
			start, has := ix.start[t.file]
			if !has {
				continue
			}
			pos = start
		}
		ix.pages = append(ix.pages, pageMark{pos: pos, label: t.label})
	}
	// Keep book order (page lists are normally in order; a stray one is
	// dropped rather than reordered).
	sorted := ix.pages[:0]
	last := -1
	for _, m := range ix.pages {
		if m.pos >= last {
			sorted = append(sorted, m)
			last = m.pos
		}
	}
	ix.pages = sorted
	ix.chapters = ix.readChapters(name)
	return ix, nil
}

// readChapters places the table of contents in the book. A book without a
// readable one has no chapters.
func (ix *bookIndex) readChapters(name string) []pageMark {
	b, err := epub.Open(name)
	if err != nil {
		return nil
	}
	defer b.Close()
	var out []pageMark
	for _, e := range b.TOC() {
		start, ok := ix.start[e.File]
		if !ok || isFileName(e.Label, e.File) {
			continue
		}
		if off, ok := ix.ids[e.File+"#"+e.ID]; ok && e.ID != "" {
			start = off
		}
		out = append(out, pageMark{pos: start, label: e.Label})
	}
	// Some list the copyright page or a map out of order. At one place the
	// later entry, the deeper level, comes last and counts.
	slices.SortStableFunc(out, func(a, b pageMark) int { return a.pos - b.pos })
	return out
}

type pageTarget struct{ file, id, label string }

var (
	navRe     = regexp.MustCompile(`(?is)<nav\b[^>]*epub:type\s*=\s*["'][^"']*\bpage-list\b[^"']*["'][^>]*>(.*?)</nav>`)
	anchorRe  = regexp.MustCompile(`(?is)<a\b[^>]*\bhref\s*=\s*["']([^"']*)["'][^>]*>(.*?)</a>`)
	tagRe     = regexp.MustCompile(`(?s)<[^>]*>`)
	pageTgtRe = regexp.MustCompile(`(?is)<pageTarget\b[^>]*>(.*?)</pageTarget>`)
	textRe    = regexp.MustCompile(`(?is)<text>(.*?)</text>`)
	srcRe     = regexp.MustCompile(`(?is)<content\b[^>]*\bsrc\s*=\s*["']([^"']*)["']`)
)

func navPageList(data []byte, dir string, resolve func(string, string) string) []pageTarget {
	m := navRe.FindSubmatch(data)
	if m == nil {
		return nil
	}
	var out []pageTarget
	for _, a := range anchorRe.FindAllSubmatch(m[1], -1) {
		label := strings.TrimSpace(htmlText(string(tagRe.ReplaceAll(a[2], nil))))
		if t, ok := target(string(a[1]), label, dir, resolve); ok {
			out = append(out, t)
		}
	}
	return out
}

func ncxPageList(data []byte, dir string, resolve func(string, string) string) []pageTarget {
	var out []pageTarget
	for _, p := range pageTgtRe.FindAllSubmatch(data, -1) {
		lm := textRe.FindSubmatch(p[1])
		sm := srcRe.FindSubmatch(p[1])
		if lm == nil || sm == nil {
			continue
		}
		if t, ok := target(string(sm[1]), strings.TrimSpace(htmlText(string(lm[1]))), dir, resolve); ok {
			out = append(out, t)
		}
	}
	return out
}

func target(href, label, dir string, resolve func(string, string) string) (pageTarget, bool) {
	if label == "" || href == "" {
		return pageTarget{}, false
	}
	file, frag, _ := strings.Cut(href, "#")
	return pageTarget{file: resolve(dir, file), id: frag, label: label}, true
}

// scanText walks an XHTML document: it returns the text offset of every
// element id, and the length of the visible text (characters, entities
// counted as one, the head, scripts and styles left out).
func scanText(data []byte) (map[string]int, int) {
	ids := map[string]int{}
	n := 0
	skip := "" // inside head/script/style: the closing tag to wait for
	inBody := !hasBody(data)
	for i := 0; i < len(data); {
		c := data[i]
		if c == '<' {
			end := tagEnd(data, i)
			tag := data[i:end]
			i = end
			if len(tag) > 1 && (tag[1] == '!' || tag[1] == '?') {
				continue
			}
			name := strings.ToLower(tagName(tag))
			closing := len(tag) > 1 && tag[1] == '/'
			if skip != "" {
				if closing && name == skip {
					skip = ""
				}
				continue
			}
			if !closing {
				switch name {
				case "head", "script", "style":
					if !selfClosing(tag) {
						skip = name
					}
					continue
				case "body":
					inBody = true
				}
				if id := attrValue(tag, "id"); id != "" {
					if _, seen := ids[id]; !seen {
						ids[id] = n
					}
				}
			}
			continue
		}
		if skip != "" || !inBody {
			i++
			continue
		}
		if c == '&' {
			if j := indexByteFrom(data, ';', i, 12); j > 0 {
				n++
				i = j + 1
				continue
			}
		}
		_, size := utf8.DecodeRune(data[i:])
		if !(c == '\n' || c == '\r' || c == '\t') {
			n++
		}
		i += size
	}
	return ids, n
}

func hasBody(data []byte) bool { return strings.Contains(strings.ToLower(string(data)), "<body") }

func tagEnd(data []byte, i int) int {
	if strings.HasPrefix(string(data[i:min(i+4, len(data))]), "<!--") {
		if j := strings.Index(string(data[i:]), "-->"); j >= 0 {
			return i + j + 3
		}
		return len(data)
	}
	quote := byte(0)
	for j := i + 1; j < len(data); j++ {
		switch c := data[j]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '>':
			return j + 1
		}
	}
	return len(data)
}

func tagName(tag []byte) string {
	s := strings.TrimLeft(string(tag[1:]), "/")
	end := strings.IndexAny(s, " \t\r\n/>")
	if end < 0 {
		end = len(s)
	}
	name := s[:end]
	if i := strings.IndexByte(name, ':'); i >= 0 {
		name = name[i+1:]
	}
	return name
}

func selfClosing(tag []byte) bool { return len(tag) > 1 && tag[len(tag)-2] == '/' }

var idAttrRe = regexp.MustCompile(`(?i)\s(?:xml:)?id\s*=\s*("([^"]*)"|'([^']*)')`)

func attrValue(tag []byte, _ string) string {
	m := idAttrRe.FindSubmatch(tag)
	if m == nil {
		return ""
	}
	if len(m[2]) > 0 {
		return string(m[2])
	}
	return string(m[3])
}

func indexByteFrom(data []byte, b byte, from, within int) int {
	for j := from + 1; j < len(data) && j <= from+within; j++ {
		if data[j] == b {
			return j
		}
		if data[j] == ' ' || data[j] == '<' {
			return -1
		}
	}
	return -1
}

func htmlText(s string) string {
	r := strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&nbsp;", " ")
	return strings.Join(strings.Fields(r.Replace(s)), " ")
}

func hasWord(list, w string) bool {
	for _, f := range strings.Fields(list) {
		if f == w {
			return true
		}
	}
	return false
}

func unescapePath(s string) (string, error) {
	if !strings.Contains(s, "%") {
		return s, nil
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if err != nil {
				return s, err
			}
			b.WriteByte(byte(v))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String(), nil
}
