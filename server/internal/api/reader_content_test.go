package api

// The web reader's book through the whole server: a book is uploaded, made
// into a KEPUB, and read back. What the answers must hold is taken from the
// book that went in and from the KEPUB as downloaded.

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"unicode/utf16"

	"bookserver/internal/content"
	"bookserver/internal/epub/epubtest"
)

// The font of the reader's book, and its UUID.
var readerFont = func() []byte {
	b := make([]byte, 2500)
	for i := range b {
		b[i] = byte(i*11 + i>>7)
	}
	return b
}()

const readerUUID = "0c9e8f7a-6b5c-4d3e-8f21-9a8b7c6d5e4f"

// readerEPUB has two chapters (one called .xml), contents two levels deep, a
// picture, a font scrambled the Adobe way (its key is the UUID's own bytes)
// and a script.
func readerEPUB(title string) []byte {
	page := func(body string) string {
		return `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><head><title>p</title></head><body>` + body + `</body></html>`
	}
	key, _ := hex.DecodeString(strings.ReplaceAll(readerUUID, "-", ""))
	font := bytes.Clone(readerFont)
	for i := range 1024 {
		font[i] ^= key[i%16]
	}
	return epubtest.Package(`<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="uid">
 <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
  <dc:identifier id="uid">urn:uuid:`+readerUUID+`</dc:identifier>
  <dc:title>`+title+`</dc:title><dc:creator>Rita Reader</dc:creator><dc:language>en</dc:language>
 </metadata>
 <manifest>
  <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
  <item id="one" href="text/one.xhtml" media-type="application/xhtml+xml"/>
  <item id="two" href="text/two.xml" media-type="application/xhtml+xml"/>
  <item id="pic" href="images/pic.png" media-type="image/png"/>
  <item id="font" href="fonts/f.otf" media-type="font/otf"/>
  <item id="js" href="run.js" media-type="text/javascript"/>
 </manifest>
 <spine><itemref idref="one"/><itemref idref="two"/></spine>
</package>`, map[string]string{
		"META-INF/encryption.xml": `<?xml version="1.0"?><encryption xmlns="urn:oasis:names:tc:opendocument:xmlns:container" xmlns:enc="http://www.w3.org/2001/04/xmlenc#"><enc:EncryptedData><enc:EncryptionMethod Algorithm="http://ns.adobe.com/pdf/enc#RC"/><enc:CipherData><enc:CipherReference URI="OEBPS/fonts/f.otf"/></enc:CipherData></enc:EncryptedData></encryption>`,
		"OEBPS/nav.xhtml": page(`<nav epub:type="toc"><ol>
			<li><span>Part One</span><ol><li><a href="text/one.xhtml">The Arrival</a></li>
			<li><a href="text/two.xml#deep"><b>2</b>. The Tide</a></li></ol></li>
			<li><a href="nav.xhtml">This list</a></li></ol></nav>`),
		"OEBPS/text/one.xhtml": page(`<h1>The Arrival</h1><p>Then she came ashore. She saw the harbour and the lamp.</p><p><img src="../images/pic.png" alt=""/></p>`),
		"OEBPS/text/two.xml":   page(`<h2 id="deep">The Tide</h2><p>The tide turned 🌊 and the gulls left.</p>`),
		"OEBPS/images/pic.png": string(epubtest.PNG(4, 4, color.Black)),
		"OEBPS/fonts/f.otf":    string(font),
		"OEBPS/run.js":         "alert(1)",
	})
}

// readerBook uploads it and waits until the KEPUB is made and the text read.
func readerBook(t *testing.T, c *contract, title string) (int64, []byte) {
	t.Helper()
	if imp := c.env.uploadBooks(map[string][]byte{title + ".epub": readerEPUB(title)}); imp.Status != Done {
		t.Fatalf("import: %+v", imp)
	}
	var found BookPage
	c.env.must(200, "GET", "/api/books?q="+url.QueryEscape(title), nil, &found)
	if len(found.Items) != 1 {
		t.Fatalf("the upload: %+v", found)
	}
	id := found.Items[0].Id
	c.mark() // the KEPUB is current
	c.waitIndexed(id)
	res, kepubData := c.env.do("GET", fmt.Sprintf("/api/books/%d/files/kepub", id), nil)
	if res.StatusCode != 200 {
		t.Fatalf("kepub: %d", res.StatusCode)
	}
	return id, kepubData
}

// unzip gives the KEPUB's files as they are in it.
func unzip(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name], _ = io.ReadAll(rc)
		rc.Close()
	}
	return out
}

// get asks for a book file without unpacking the answer.
func get(t *testing.T, method, url, accept string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	// Set by hand, so that the client leaves the answer compressed.
	req.Header.Set("Accept-Encoding", accept)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, body
}

// sentenceText is the text of each sentence span of a page, read as XML.
func sentenceText(t *testing.T, page []byte) map[string][]uint16 {
	t.Helper()
	d := xml.NewDecoder(bytes.NewReader(page))
	out := map[string][]uint16{}
	var open []string
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		switch v := tok.(type) {
		case xml.StartElement:
			id := ""
			for _, a := range v.Attr {
				if a.Name.Local == "id" && strings.HasPrefix(a.Value, "kobo.") {
					id = a.Value
				}
			}
			open = append(open, id)
		case xml.EndElement:
			open = open[:len(open)-1]
		case xml.CharData:
			for _, id := range open {
				if id != "" {
					out[id] = append(out[id], utf16.Encode([]rune(string(v)))...)
				}
			}
		}
	}
}

// marked is the text of a range that lies within one sentence.
func marked(t *testing.T, page []byte, r ReaderRange) string {
	t.Helper()
	if r.Start.Span != r.End.Span {
		t.Fatalf("range over two sentences: %+v", r)
	}
	s := sentenceText(t, page)[r.Start.Span]
	if r.Start.Char < 0 || r.End.Char > len(s) || r.Start.Char >= r.End.Char {
		t.Fatalf("range %+v does not fit %q", r, string(utf16.Decode(s)))
	}
	return string(utf16.Decode(s[r.Start.Char:r.End.Char]))
}

func TestReaderBook(t *testing.T) {
	env := newAPIEnv(t)
	c := newContract(t, env)
	id, kepubData := readerBook(t, c, "Reader Cove")
	files := unzip(t, kepubData)
	sum := sha256.Sum256(kepubData)
	sha := hex.EncodeToString(sum[:])
	base := fmt.Sprintf("/reader/%d", id)

	b := decode[ReaderBook](t, c.call(200, "GET", base, nil))
	if b.Title != "Reader Cove" || b.Sha != sha {
		t.Errorf("title %q, sha %s, want the KEPUB's %s", b.Title, b.Sha, sha)
	}
	// The conversion puts a blank page of its own in front; like every file of
	// the reading order it is a chapter and has its share, as on the Kobo.
	order := []string{"OEBPS/kepubify-titlepage-dummy.xhtml", "OEBPS/text/one.xhtml", "OEBPS/text/two.xml"}
	if len(b.Chapters) != len(order) {
		t.Fatalf("chapters: %+v", b.Chapters)
	}
	var total, before int64
	for _, f := range order {
		if len(files[f]) == 0 {
			t.Fatalf("the KEPUB has no %s", f)
		}
		total += int64(len(files[f]))
	}
	for i, f := range order {
		size := int64(len(files[f]))
		want := ReaderChapter{File: f, MediaType: "application/xhtml+xml", Size: size,
			Start: float64(before) / float64(total), Share: float64(size) / float64(total)}
		if b.Chapters[i] != want {
			t.Errorf("chapter %d = %+v, want %+v", i, b.Chapters[i], want)
		}
		before += size
	}
	var contents []string
	for _, e := range b.Contents {
		line := fmt.Sprintf("%d %s", e.Depth, e.Title)
		if e.File != nil {
			line += " > " + *e.File
		}
		if e.Id != nil {
			line += " #" + *e.Id
		}
		contents = append(contents, line)
	}
	want := []string{
		"0 Part One",
		"1 The Arrival > OEBPS/text/one.xhtml",
		"1 2. The Tide > OEBPS/text/two.xml #deep",
		"0 This list", // not a chapter: nowhere to go
	}
	if strings.Join(contents, "\n") != strings.Join(want, "\n") {
		t.Errorf("contents:\n%s\nwant:\n%s", strings.Join(contents, "\n"), strings.Join(want, "\n"))
	}

	// ---- files ----
	at := func(sha, path string) string { return env.ts.URL + "/api" + base + "/files/" + sha + "/" + path }
	res, body := get(t, "GET", at(sha, "OEBPS/text/one.xhtml"), "br, gzip")
	if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "gzip" || res.ContentLength != int64(len(body)) {
		t.Fatalf("chapter: %d, encoding %q, length %d of %d", res.StatusCode, res.Header.Get("Content-Encoding"), res.ContentLength, len(body))
	}
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(gz); err != nil || !bytes.Equal(got, files["OEBPS/text/one.xhtml"]) {
		t.Errorf("chapter gunzipped: %d bytes, %v", len(got), err)
	}
	for header, want := range map[string]string{
		"Content-Type":            "application/xhtml+xml",
		"Cache-Control":           "public, max-age=31536000, immutable",
		"Content-Security-Policy": "script-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'",
		"X-Content-Type-Options":  "nosniff",
		"Vary":                    "Accept-Encoding",
	} {
		if got := res.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	for _, accept := range []string{"identity", "gzip;q=0", "br"} {
		res, body = get(t, "GET", at(sha, "OEBPS/text/two.xml"), accept)
		if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "" || !bytes.Equal(body, files["OEBPS/text/two.xml"]) {
			t.Errorf("Accept-Encoding %q: %d, encoding %q, %d bytes", accept, res.StatusCode, res.Header.Get("Content-Encoding"), len(body))
		}
	}
	if res.Header.Get("Content-Type") != "application/xhtml+xml" {
		t.Errorf("the .xml chapter is sent as %q", res.Header.Get("Content-Type"))
	}
	res, body = get(t, "GET", at(sha, "OEBPS/fonts/f.otf"), "gzip")
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "font/otf" || !bytes.Equal(body, readerFont) {
		t.Errorf("the font: %d %q, unscrambled %v", res.StatusCode, res.Header.Get("Content-Type"), bytes.Equal(body, readerFont))
	}
	res, body = get(t, "HEAD", at(sha, "OEBPS/images/pic.png"), "identity")
	if res.StatusCode != 200 || res.ContentLength != int64(len(files["OEBPS/images/pic.png"])) || len(body) != 0 {
		t.Errorf("HEAD: %d, length %d, body %d", res.StatusCode, res.ContentLength, len(body))
	}
	if _, ok := files["OEBPS/run.js"]; !ok {
		t.Error("the KEPUB lost the script, so the next check says nothing")
	}
	for what, address := range map[string]string{
		"a script":         at(sha, "OEBPS/run.js"),
		"an old sha":       at(strings.Repeat("0", 64), "OEBPS/text/one.xhtml"),
		"no such file":     at(sha, "OEBPS/text/three.xhtml"),
		"another spelling": at(sha, "oebps/text/one.xhtml"),
		"a way out":        at(sha, "OEBPS/..%2F..%2Fbookserver.db"),
		"a book not there": env.ts.URL + "/api/reader/999999/files/" + sha + "/OEBPS/text/one.xhtml",
		"a folder":         at(sha, "OEBPS"),
	} {
		res, body := get(t, "GET", address, "identity")
		if res.StatusCode != 404 || res.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %q %s", what, res.StatusCode, res.Header.Get("Content-Type"), clip(body))
		}
	}

	// ---- finding a search hit ----
	find := func(status int, q, file string, match int) ReaderRange {
		t.Helper()
		data := c.call(status, "GET", fmt.Sprintf("%s/find?q=%s&file=%s&match=%d", base, url.QueryEscape(q), url.QueryEscape(file), match), nil)
		if status != 200 {
			return ReaderRange{}
		}
		r := decode[ReaderRange](t, data)
		if r.File != file {
			t.Errorf("range in %q, asked for %q", r.File, file)
		}
		return r
	}
	chapter := files["OEBPS/text/one.xhtml"]
	// "the" is on more than half of all pages, so the search takes the word
	// being typed as a whole word: "Then" is not a match of it. Without that,
	// match 0 would be in "Then".
	unsettled, ok := content.FindPassage(chapter, content.ParseQuery("the"), 0)
	if got := marked(t, chapter, rangeOut(unsettled)); !ok || got != "The" {
		t.Fatalf("without settling, match 0 marks %q: this test proves nothing", got)
	}
	// Heading "The Arrival" is match 0 either way, so look at the ones after it.
	first, second := find(200, "the", "OEBPS/text/one.xhtml", 1), find(200, "the", "OEBPS/text/one.xhtml", 2)
	if got := marked(t, chapter, first); got != "the" {
		t.Errorf("match 1 marks %q", got)
	}
	s := string(utf16.Decode(sentenceText(t, chapter)[first.Start.Span]))
	if want := strings.Index(s, "the harbour"); first.Start.Char != want {
		t.Errorf("match 1 starts at %d of %q, want %d", first.Start.Char, s, want)
	}
	if want := strings.Index(s, "the lamp"); second.Start.Char != want || second.Start.Span != first.Start.Span {
		t.Errorf("match 2 = %+v in %q, want to start at %d", second, s, want)
	}
	if got := marked(t, files["OEBPS/text/two.xml"], find(200, "gulls", "OEBPS/text/two.xml", 0)); got != "gulls" {
		t.Errorf("after the emoji: %q", got)
	}
	if again := find(200, "the", "OEBPS/text/one.xhtml", 99); again != find(200, "the", "OEBPS/text/one.xhtml", 0) {
		t.Error("a match that is not there gives the first")
	}
	find(404, "windmill", "OEBPS/text/one.xhtml", 0)
	find(404, "tide", "OEBPS/nav.xhtml", 0) // not a chapter
	find(400, "  ", "OEBPS/text/one.xhtml", 0)
	c.call(404, "GET", "/reader/999999", nil)
	c.call(404, "GET", "/reader/999999/find?q=tide&file=x", nil)

	// ---- the file changes, and goes ----
	c.call(200, "PATCH", fmt.Sprintf("/books/%d/details", id), map[string]any{"set": map[string]any{"title": "Reader Cove Again"}})
	c.mark()
	b2 := decode[ReaderBook](t, c.call(200, "GET", base, nil))
	if b2.Sha == sha || b2.Title != "Reader Cove Again" {
		t.Fatalf("after renaming: %q %s", b2.Title, b2.Sha)
	}
	if res, _ := get(t, "GET", at(sha, "OEBPS/text/one.xhtml"), "identity"); res.StatusCode != 404 {
		t.Errorf("the old file's address answers %d", res.StatusCode)
	}
	if res, _ := get(t, "GET", at(b2.Sha, "OEBPS/text/one.xhtml"), "identity"); res.StatusCode != 200 {
		t.Errorf("the new file's address answers %d", res.StatusCode)
	}
	c.call(204, "DELETE", fmt.Sprintf("/books/%d", id), nil)
	c.call(404, "GET", base, nil)
	if res, _ := get(t, "GET", at(b2.Sha, "OEBPS/text/one.xhtml"), "identity"); res.StatusCode != 404 {
		t.Errorf("a deleted book's file answers %d", res.StatusCode)
	}
}
