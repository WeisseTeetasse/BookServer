package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
)

// readerHighlights calls the web reader's highlight operations on a book of
// its own and returns those not built yet: none.
func (c *contract) readerHighlights(int64) []string {
	c.t.Helper()
	book, _ := readerBook(c.t, c, "Contract Marks")
	base := fmt.Sprintf("/reader/%d/highlights", book)
	list := func() []ReaderHighlight {
		c.t.Helper()
		return decode[ReaderHighlightList](c.t, c.call(200, "GET", base, nil)).Items
	}
	if got := list(); len(got) != 0 {
		c.t.Errorf("a new book: %+v", got)
	}
	// The words as the search finds them in the chapter.
	at := decode[ReaderRange](c.t, c.call(200, "GET", fmt.Sprintf("/reader/%d/find?q=%s&file=%s&match=0",
		book, url.QueryEscape(`"the harbour"`), url.QueryEscape("OEBPS/text/one.xhtml")), nil))
	const id = "3b241101-e2bb-4255-8caf-4136c566a962"
	body := map[string]any{"id": id, "text": "the harbour", "range": at}

	mark := c.mark()
	made := decode[ReaderHighlight](c.t, c.call(200, "POST", base, body))
	c.sent(mark, "highlights", `{"bookIds":[%d]}`, book)
	if made.Kind != "highlight" || made.Source != "web" || made.Text != "the harbour" || made.Range == nil || *made.Range != at || made.Note != nil {
		c.t.Errorf("made: %+v %+v", made, made.Range)
	}
	if again := decode[ReaderHighlight](c.t, c.call(200, "POST", base, body)); again.Id != made.Id {
		c.t.Errorf("sent again: %d, was %d", again.Id, made.Id)
	}
	if got := list(); len(got) != 1 || got[0].Id != made.Id || got[0].Range == nil || *got[0].Range != at {
		c.t.Errorf("list: %+v", got)
	}
	c.call(400, "POST", base, "{")
	c.call(400, "POST", base, map[string]any{"id": id, "text": "", "range": at})
	c.call(404, "POST", "/reader/999999/highlights", body)
	c.call(404, "GET", "/reader/999999/highlights", nil)

	one := fmt.Sprintf("%s/%d", base, made.Id)
	mark = c.mark()
	noted := decode[ReaderHighlight](c.t, c.call(200, "PATCH", one, map[string]any{"note": "where she lands"}))
	c.sent(mark, "highlights", `{"bookIds":[%d]}`, book)
	if noted.Kind != "note" || noted.Note == nil || *noted.Note != "where she lands" {
		c.t.Errorf("noted: %+v", noted)
	}
	// It shows with the app's other highlights, as made on the web.
	page := decode[HighlightPage](c.t, c.call(200, "GET", fmt.Sprintf("/highlights?bookId=%d", book), nil))
	if len(page.Items) != 1 || page.Items[0].Source != "web" || page.Items[0].DeviceName != nil {
		c.t.Errorf("highlights: %+v", page.Items)
	}
	// A Kobo's note changes only on the Kobo.
	if _, err := c.env.srv.Highlights.FromKobo(context.Background(), 0, book, []json.RawMessage{[]byte(
		`{"id":"kobo-mark","type":"highlight","highlightedText":"the lamp","location":{"span":{}}}`)}); err != nil {
		c.t.Fatal(err)
	}
	kobo := list()
	if len(kobo) != 2 {
		c.t.Fatalf("with a Kobo's: %+v", kobo)
	}
	for _, h := range kobo {
		if h.Source == "kobo" {
			c.call(409, "PATCH", fmt.Sprintf("%s/%d", base, h.Id), map[string]any{"note": "x"})
			c.call(204, "DELETE", fmt.Sprintf("/highlights/%d", h.Id), nil)
		}
	}
	c.call(404, "PATCH", base+"/999999", map[string]any{"note": "x"})
	c.call(204, "DELETE", fmt.Sprintf("/highlights/%d", made.Id), nil)
	c.call(404, "PATCH", one, map[string]any{"note": "too late"})
	if got := list(); len(got) != 0 {
		c.t.Errorf("after deleting: %+v", got)
	}
	return nil
}
