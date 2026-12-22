// Package review is the one queue of things that wait for the user's
// decision, whatever produced them. A feature registers a kind (its actions
// and how to carry them out), adds items as it finds them and removes them
// when they no longer apply. Items are rows in review_items; each kind keeps
// its details in its own tables.
package review

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

var ErrBadAction = errors.New("action not allowed for this item")

// ErrStale refuses a decision made on values that are no longer the current
// ones; nothing was changed.
var ErrStale = errors.New("the values changed since they were shown; look at them again")

// Decision is what the user chose for an item.
type Decision struct {
	Action string
	Choice *int64 // kind-specific pick
	// Seen holds the values the user was looking at, for kinds whose values
	// can change while the item waits; nil: the client did not say.
	Seen []SeenValue
}

// SeenValue is one field as both sides were shown.
type SeenValue struct{ Field, Library, Hardcover string }

// Kind describes one kind of review item.
type Kind struct {
	// Actions the item accepts, in the order a UI should offer them.
	Actions []string
	// Resolve carries out the decision. It returns the book that remains
	// when the decision removed one (0 otherwise). The item is deleted
	// afterwards.
	Resolve func(ctx context.Context, item dbq.ReviewItem, d Decision) (keptBookID int64, err error)
}

type Queue struct {
	Store *store.Store
	// Notify publishes the `review` event (action "added" or "resolved").
	Notify func(action string, itemIDs []int64)

	mu    sync.RWMutex
	kinds map[string]Kind
}

func (q *Queue) Register(kind string, k Kind) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.kinds == nil {
		q.kinds = map[string]Kind{}
	}
	q.kinds[kind] = k
}

// Actions returns what an item of this kind accepts.
func (q *Queue) Actions(kind string) []string {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return slices.Clone(q.kinds[kind].Actions)
}

// Item is what a feature adds.
type Item struct {
	Kind        string
	BookID      int64
	OtherBookID int64 // optional
	Reason      string
}

// AddTx queues an item inside the caller's transaction (so the item and the
// change that caused it are stored together). Adding the same kind and book
// again updates it. Call Added after the commit.
func AddTx(ctx context.Context, qq *dbq.Queries, it Item) (dbq.ReviewItem, error) {
	return qq.AddReviewItem(ctx, dbq.AddReviewItemParams{
		Kind: it.Kind, BookID: it.BookID,
		OtherBookID: sql.NullInt64{Int64: it.OtherBookID, Valid: it.OtherBookID != 0},
		Reason:      it.Reason, CreatedAt: time.Now().UTC(),
	})
}

// Add queues an item on its own and publishes the event.
func (q *Queue) Add(ctx context.Context, it Item) (dbq.ReviewItem, error) {
	row, err := AddTx(ctx, q.Store.WQ, it)
	if err == nil {
		q.Added(row.ID)
	}
	return row, err
}

// Added publishes items stored with AddTx.
func (q *Queue) Added(ids ...int64) {
	for _, id := range ids {
		if it, err := q.Store.RQ.GetReviewItem(context.Background(), id); err == nil {
			msg := fmt.Sprintf("Book %d needs a decision on the review page: %s.", it.BookID, kindText(it.Kind))
			if it.Reason != "" {
				msg = strings.TrimSuffix(msg, ".") + " (" + it.Reason + ")."
			}
			slog.Info(msg, "code", "REV-110", "book", it.BookID, "item", it.ID)
		}
	}
	q.notify("added", ids)
}

// kindText names a kind of item in words, for the log.
func kindText(kind string) string {
	switch kind {
	case "duplicate":
		return "possible duplicate"
	case "hardcover.match":
		return "uncertain Hardcover match"
	case "hardcover.gone":
		return "linked book is gone on Hardcover"
	case "hardcover.conflict":
		return "Hardcover sync conflict"
	case KindRate:
		return "rating and review of a finished book"
	case KindReread:
		return "is this book being read again"
	}
	return kind
}

// RemoveTx drops the item of this kind for a book inside the caller's
// transaction, e.g. when the question was settled some other way. Call
// Resolved with the returned ids after the commit.
func RemoveTx(ctx context.Context, qq *dbq.Queries, kind string, bookID int64) ([]int64, error) {
	return qq.DeleteReviewItemFor(ctx, dbq.DeleteReviewItemForParams{Kind: kind, BookID: bookID})
}

// Remove is RemoveTx on its own, with the event.
func (q *Queue) Remove(ctx context.Context, kind string, bookID int64) error {
	ids, err := RemoveTx(ctx, q.Store.WQ, kind, bookID)
	if err == nil {
		q.Resolved(ids...)
	}
	return err
}

// Resolved publishes items removed with RemoveTx.
func (q *Queue) Resolved(ids ...int64) { q.notify("resolved", ids) }

// Resolve is Decide with an action and a pick only.
func (q *Queue) Resolve(ctx context.Context, id int64, action string, choice *int64) (int64, error) {
	return q.Decide(ctx, id, Decision{Action: action, Choice: choice})
}

// Decide carries out a decision. sql.ErrNoRows means no such item, ErrStale
// that it was made on old values.
func (q *Queue) Decide(ctx context.Context, id int64, d Decision) (int64, error) {
	item, err := q.Store.RQ.GetReviewItem(ctx, id)
	if err != nil {
		return 0, err
	}
	q.mu.RLock()
	k, ok := q.kinds[item.Kind]
	q.mu.RUnlock()
	if !ok || !slices.Contains(k.Actions, d.Action) {
		return 0, fmt.Errorf("%w: %q (allowed: %v)", ErrBadAction, d.Action, k.Actions)
	}
	kept, err := k.Resolve(ctx, item, d)
	if err != nil {
		return 0, err
	}
	// The resolver may already have removed it (a deleted book takes its
	// items along); deleting again is harmless.
	if err := q.Store.WQ.DeleteReviewItem(ctx, id); err != nil {
		return 0, err
	}
	q.notify("resolved", []int64{id})
	msg := fmt.Sprintf("Review decision for book %d (%s): %s.", item.BookID, kindText(item.Kind), d.Action)
	if kept != 0 && kept != item.BookID {
		msg = strings.TrimSuffix(msg, ".") + fmt.Sprintf(", book %d stays.", kept)
	}
	slog.Info(msg, "code", "REV-120", "book", item.BookID, "item", id)
	return kept, nil
}

func (q *Queue) notify(action string, ids []int64) {
	if len(ids) > 0 && q.Notify != nil {
		q.Notify(action, ids)
	}
}
