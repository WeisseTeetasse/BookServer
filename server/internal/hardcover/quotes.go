package hardcover

import (
	"context"
	"errors"
)

// Quotes in the Hardcover reading journal (feat/highlights). Checked live on
// the test account (2026-12-16): insert_reading_journal with event "quote",
// entry, book_id, privacy_setting_id, tags [] and metadata.position
// {type: "pages", value}; update_reading_journal and delete_reading_journal
// by id.

// Quotes is the highlights package's view of Hardcover.
type Quotes struct{ S *Service }

func (q Quotes) Ready() bool { return q.S != nil && q.S.Client.HasToken() }

func (q Quotes) SaveQuote(ctx context.Context, journalID, hcBookID int64, text string, page int, privacy int) (int64, error) {
	obj := map[string]any{"entry": text, "privacy_setting_id": privacy, "event": "quote", "tags": []any{}}
	if page > 0 {
		obj["metadata"] = map[string]any{"position": map[string]any{"type": "pages", "value": page}}
	}
	var out struct {
		Res *struct {
			ID     int64   `json:"id"`
			Errors *string `json:"errors"`
		} `json:"res"`
	}
	if journalID > 0 {
		err := q.S.Client.Do(ctx, Background, "UpdateQuote",
			`mutation UpdateQuote($id: Int!, $o: ReadingJournalUpdateType!) { res: update_reading_journal(id: $id, object: $o) { id errors } }`,
			map[string]any{"id": journalID, "o": obj}, &out)
		if err != nil {
			return 0, err
		}
		if out.Res == nil || out.Res.ID == 0 {
			// Gone on Hardcover (deleted there): add it again.
			journalID = 0
		} else if out.Res.Errors != nil && *out.Res.Errors != "" {
			return 0, errors.New(*out.Res.Errors)
		} else {
			return out.Res.ID, nil
		}
	}
	obj["book_id"] = hcBookID
	err := q.S.Client.Do(ctx, Background, "AddQuote",
		`mutation AddQuote($o: ReadingJournalCreateType!) { res: insert_reading_journal(object: $o) { id errors } }`,
		map[string]any{"o": obj}, &out)
	if err != nil {
		return 0, err
	}
	if out.Res == nil || out.Res.ID == 0 {
		if out.Res != nil && out.Res.Errors != nil {
			return 0, errors.New(*out.Res.Errors)
		}
		return 0, errors.New("hardcover did not return the new quote")
	}
	return out.Res.ID, nil
}

func (q Quotes) DeleteQuote(ctx context.Context, journalID int64) error {
	var out struct {
		Res *struct {
			ID int64 `json:"id"`
		} `json:"res"`
	}
	return q.S.Client.Do(ctx, Background, "DeleteQuote",
		`mutation DeleteQuote($id: Int!) { res: delete_reading_journal(id: $id) { id } }`,
		map[string]any{"id": journalID}, &out)
}
