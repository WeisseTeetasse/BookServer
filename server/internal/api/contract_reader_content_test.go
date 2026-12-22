package api

import (
	"fmt"
	"io"
	"net/http"
	"strings"
)

// notBuilt checks the answer of a call that is not built yet.
func (c *contract) notBuilt(data []byte) {
	c.t.Helper()
	if got := decode[Error](c.t, data).Error; got != "not built yet" {
		c.t.Errorf("error of an unbuilt call: %q", got)
	}
}

// readerContent calls the web reader's book operations on a book of its own
// and returns those not built yet: none. TestReaderBook checks what they
// answer; here each call is held against the spec.
func (c *contract) readerContent(int64) []string {
	c.t.Helper()
	id, _ := readerBook(c.t, c, "Contract Cove")
	base := fmt.Sprintf("/reader/%d", id)
	b := decode[ReaderBook](c.t, c.call(200, "GET", base, nil))
	if b.Title != "Contract Cove" || len(b.Chapters) != 3 || len(b.Contents) != 4 {
		c.t.Errorf("reader book: %+v", b)
	}
	r := decode[ReaderRange](c.t, c.call(200, "GET", base+"/find?q=tide&file=OEBPS%2Ftext%2Ftwo.xml&match=1", nil))
	if r.File != "OEBPS/text/two.xml" || r.End.Char-r.Start.Char != 4 {
		c.t.Errorf("found: %+v", r)
	}
	c.call(400, "GET", base+"/find?q=tide", nil) // no file
	c.call(404, "GET", "/reader/999999", nil)
	// The script: a JSON answer the spec's router can check.
	c.send(404, "GET", base+"/files/"+b.Sha+"/run.js", "", nil)
	// A file's path holds slashes, which the spec's router cannot express.
	res, err := http.Get(c.env.ts.URL + "/api" + base + "/files/" + b.Sha + "/OEBPS/text/one.xhtml")
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), "came ashore.") {
		c.t.Errorf("a file in a folder of the book: %d %s", res.StatusCode, clip(body))
	}
	c.hit["getReaderFile"] = true // answered, checked above and in TestReaderBook
	return nil
}
