package hardcover

import (
	"context"
	"errors"
	"fmt"

	"bookserver/internal/review"
	"bookserver/internal/store/dbq"
)

// Review items for matching. A book whose match is uncertain, or that was
// not found at all, waits in the shared review queue until the user picks
// its Hardcover book or says there is none. Matching adds and removes the
// items in the same transaction as its hc_matches row.
const (
	ReviewKind = "hardcover.match"

	ReasonUncertain = "uncertain" // candidates found, none convincing
	ReasonNotFound  = "notFound"  // nothing plausible found

	ActionLink    = "link"    // choice = the Hardcover book id
	ActionNoMatch = "noMatch" // no Hardcover book fits
)

// ReviewQueueKind is what to register with the review queue.
func (s *Service) ReviewQueueKind() review.Kind {
	return review.Kind{
		Actions: []string{ActionLink, ActionNoMatch},
		Resolve: func(ctx context.Context, item dbq.ReviewItem, d review.Decision) (int64, error) {
			switch d.Action {
			case ActionLink:
				if d.Choice == nil || *d.Choice <= 0 {
					return 0, fmt.Errorf("%w: link needs the Hardcover book as choice", review.ErrBadAction)
				}
				_, err := s.SetMatch(ctx, item.BookID, *d.Choice)
				return 0, err
			case ActionNoMatch:
				_, err := s.SetMatch(ctx, item.BookID, 0)
				return 0, err
			}
			return 0, errors.New("unknown action")
		},
	}
}
