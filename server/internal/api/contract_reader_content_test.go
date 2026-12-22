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

// readerContent calls the web reader's book operations and returns those not
// built yet. Until they are, they answer 501.
func (c *contract) readerContent(book int64) []string {
	c.t.Helper()
	base := fmt.Sprintf("/reader/%d", book)
	c.notBuilt(c.call(501, "GET", base, nil))
	c.notBuilt(c.call(501, "GET", base+"/find?q=light&file=OEBPS%2Fch1.xhtml&match=0", nil))
	c.call(400, "GET", base+"/find?q=light", nil) // no file
	c.notBuilt(c.send(501, "GET", base+"/files/abc/cover.jpg", "", nil))
	// A file's path holds slashes, which the spec's router cannot express.
	res, err := http.Get(c.env.ts.URL + "/api" + base + "/files/abc/OEBPS/Text/ch1.xhtml")
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusNotImplemented || !strings.Contains(string(body), "not built yet") {
		c.t.Errorf("a file in a folder of the book: %d %s", res.StatusCode, body)
	}
	return []string{"getReaderBook", "findInBook", "getReaderFile"}
}
