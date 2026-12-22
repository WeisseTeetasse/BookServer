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

type interactiveKey struct{}

// WithInteractive marks work someone is waiting for: its quote requests go
// ahead of background ones.
func WithInteractive(ctx context.Context) context.Context {
	return context.WithValue(ctx, interactiveKey{}, true)
}

func quotePriority(ctx context.Context) Priority {
	if ctx.Value(interactiveKey{}) != nil {
		return Interactive
	}
	return Background
}

// Ready: a Hardcover token is set (its account may still be loading; Begin
// says whether quotes can be sent now).
func (q Quotes) Ready() bool { return q.S != nil && q.S.Client.HasToken() }

// Begin starts the work on one quote: the returned context is bound to the
// current token's account, and it is refused (ErrNoToken, ErrAccountPending)
// until that account's shelf was fetched in full. Until then the library may
// still hold the old account's journal ids and manual choices (account.go).
func (q Quotes) Begin(ctx context.Context) (context.Context, error) {
	if !q.Ready() {
		return ctx, ErrNoToken
	}
	ctx, fp := q.S.Client.Pin(ctx)
	if !q.S.cacheReadyFor(ctx, fp) {
		return ctx, ErrAccountPending
	}
	return ctx, nil
}

// Commit runs record, the local note of a quote change made with Begin's
// context, only while that account is still the current one
// (ErrAccountChanged otherwise), so a late answer never records one
// account's journal id against another.
func (q Quotes) Commit(ctx context.Context, record func() error) error {
	return q.S.commitFor(ctx, record)
}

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
		err := q.S.Client.Do(ctx, quotePriority(ctx), "UpdateQuote",
			`mutation UpdateQuote($id: Int!, $o: ReadingJournalUpdateType!) { res: update_reading_journal(id: $id, object: $o) { id errors } }`,
			map[string]any{"id": journalID, "o": obj}, &out)
		if err != nil {
			return 0, err
		}
		if out.Res != nil && out.Res.Errors != nil && *out.Res.Errors != "" {
			return 0, errors.New(*out.Res.Errors)
		}
		if out.Res != nil && out.Res.ID != 0 {
			return out.Res.ID, nil
		}
		// No error and no entry. Added again only when it really is gone, or
		// the quote would be there twice. (Checked live 2026-12-22: Hardcover
		// answers a change to a deleted entry as if it had worked.)
		there, err := q.QuoteExists(ctx, journalID)
		if err != nil {
			return 0, err
		}
		if there {
			return 0, errors.New("hardcover did not confirm the changed quote")
		}
	}
	obj["book_id"] = hcBookID
	err := q.S.Client.DoOnce(ctx, quotePriority(ctx), "AddQuote",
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

// QuoteExists asks whether a reading journal entry is still on Hardcover.
// The answer to a change does not say so: see SaveQuote.
func (q Quotes) QuoteExists(ctx context.Context, journalID int64) (bool, error) {
	var out struct {
		Found []struct {
			ID int64 `json:"id"`
		} `json:"reading_journals"`
	}
	err := q.S.Client.Do(ctx, quotePriority(ctx), "QuoteExists",
		`query QuoteExists($id: bigint!) { reading_journals(where: {id: {_eq: $id}}) { id } }`,
		map[string]any{"id": journalID}, &out)
	if err == nil && out.Found == nil { // no list, not an empty one
		return false, errors.New("hardcover did not say whether the quote is still there")
	}
	return len(out.Found) > 0, err
}

// FindQuotes lists the user's own quotes of a book with exactly this text,
// oldest first.
func (q Quotes) FindQuotes(ctx context.Context, hcBookID int64, text string) ([]int64, error) {
	me, err := q.S.account(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		Found []struct {
			ID int64 `json:"id"`
		} `json:"reading_journals"`
	}
	err = q.S.Client.Do(ctx, quotePriority(ctx), "FindQuotes",
		`query FindQuotes($uid: Int!, $book: Int!, $text: String!) { reading_journals(where: {user_id: {_eq: $uid}, event: {_eq: "quote"}, book_id: {_eq: $book}, entry: {_eq: $text}}, order_by: {id: asc}) { id } }`,
		map[string]any{"uid": me.ID, "book": hcBookID, "text": text}, &out)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(out.Found))
	for _, f := range out.Found {
		ids = append(ids, f.ID)
	}
	return ids, nil
}

func (q Quotes) DeleteQuote(ctx context.Context, journalID int64) error {
	var out struct {
		Res *struct {
			ID int64 `json:"id"`
		} `json:"res"`
	}
	return q.S.Client.Do(ctx, quotePriority(ctx), "DeleteQuote",
		`mutation DeleteQuote($id: Int!) { res: delete_reading_journal(id: $id) { id } }`,
		map[string]any{"id": journalID}, &out)
}
