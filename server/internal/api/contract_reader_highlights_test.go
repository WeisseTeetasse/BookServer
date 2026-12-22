package api

import "fmt"

// readerHighlights calls the web reader's highlight operations and returns
// those not built yet. Until they are, they answer 501.
func (c *contract) readerHighlights(book int64) []string {
	c.t.Helper()
	base := fmt.Sprintf("/reader/%d/highlights", book)
	c.notBuilt(c.call(501, "GET", base, nil))
	spot := func(char int) map[string]any { return map[string]any{"span": "kobo.1.1", "char": char} }
	c.notBuilt(c.call(501, "POST", base, map[string]any{"id": "0f8fad5b-d9cb-469f-a165-70867728950e", "text": "the lamp",
		"range": map[string]any{"file": "OEBPS/ch1.xhtml", "start": spot(0), "end": spot(8)}}))
	c.call(400, "POST", base, "{")
	c.notBuilt(c.call(501, "PATCH", base+"/1", map[string]any{"note": "a note"}))
	return []string{"listReaderHighlights", "createReaderHighlight", "updateReaderHighlight"}
}
