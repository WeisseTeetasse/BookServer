package hardcover

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
)

// keyQuota keeps the request allowance Hardcover last reported, so that
// "requests left today" is still there after a restart or an update, and
// background work still knows when to stop.
const keyQuota = "hardcover.quota"

type savedQuota struct {
	Token string `json:"token"` // fingerprint of the account's token
	Quota Quota  `json:"quota"`
}

// saveQuotaLoop writes the allowance down whenever a response reported it.
// The write is apart from the request, which may run while the database's one
// writer is taken.
func (s *Service) saveQuotaLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.quotaSeen:
			s.saveQuota(ctx)
		}
	}
}

func (s *Service) saveQuota(ctx context.Context) {
	q := s.Client.Quota()
	if !q.Known {
		return
	}
	b, _ := json.Marshal(savedQuota{Token: s.Client.TokenFingerprint(), Quota: q})
	if err := s.putSetting(ctx, keyQuota, string(b)); err != nil && ctx.Err() == nil {
		slog.Warn("Could not save how many Hardcover requests are left", "code", "HC-911", "err", err)
	}
}

// loadQuota takes up the saved allowance, unless it is of another account or
// of a day that is over.
func (s *Service) loadQuota(ctx context.Context) {
	v, err := s.setting(ctx, keyQuota)
	if err != nil || v == "" {
		return
	}
	var saved savedQuota
	if json.Unmarshal([]byte(v), &saved) != nil || saved.Token != s.Client.TokenFingerprint() {
		return
	}
	if q := saved.Quota; q.Known && q.DailyReset.After(time.Now()) {
		s.Client.restoreQuota(q)
	}
}
