package api

import (
	"fmt"
	"time"
)

// readerPlace calls the web reader's place operations and returns those not
// built yet. Until they are, they answer 501.
func (c *contract) readerPlace(book int64) []string {
	c.t.Helper()
	base := fmt.Sprintf("/reader/%d/place", book)
	now := time.Now().UTC().Format(time.RFC3339)
	c.notBuilt(c.call(501, "GET", base, nil))
	c.notBuilt(c.call(501, "PUT", base, map[string]any{"session": "contract-1", "at": now, "file": "OEBPS/ch1.xhtml",
		"span": "kobo.1.1", "page": 1, "pages": 3, "seconds": 30, "lookup": false, "lookupSeconds": 0, "finished": false}))
	c.call(400, "PUT", base, "{")
	c.notBuilt(c.call(501, "POST", base+"/choose", map[string]any{"keep": "otherPlace", "otherAt": now}))
	c.call(400, "POST", base+"/choose", map[string]any{"keep": "neither", "otherAt": now})
	// A change of place, from either side, tells open windows.
	at := c.mark()
	c.env.srv.NotifyPlace(book)
	c.sent(at, "place", `{"bookId":%d}`, book)
	return []string{"getReaderPlace", "reportReaderPlace", "chooseReaderPlace"}
}
