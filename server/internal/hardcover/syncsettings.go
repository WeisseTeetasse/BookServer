package hardcover

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// Two-way sync rules. Every rule is a setting so the person's preferences
// can be filled in without code changes; DefaultSyncSettings holds the
// proposed defaults.

const keySync = "hardcover.sync"

// Directions of a field.
const (
	DirBoth = "both"
	DirTo   = "toHardcover"
	DirFrom = "fromHardcover"
	DirOff  = "off"
)

// SyncSettings are the two-way sync rules (stored as JSON in settings).
type SyncSettings struct {
	// Enabled is the master switch. Off: nothing is pushed or pulled (the
	// preview still shows what would happen).
	Enabled bool `json:"enabled"`

	// Direction per field: both | toHardcover | fromHardcover | off.
	Status   string `json:"status"`
	Progress string `json:"progress"`
	Rating   string `json:"rating"`
	Dates    string `json:"dates"` // started and finished
	Lists    string `json:"lists"` // shelves <-> Hardcover lists (needs shelves; not active yet)

	// StatusFromHardcover limits which Hardcover statuses come back:
	// all | readOnly (only "read" is taken over).
	StatusFromHardcover string `json:"statusFromHardcover"`

	// Conflicts: what wins when both sides changed the same field since the
	// last sync: newest | hardcover | library | ask (review queue).
	Conflicts string `json:"conflicts"`

	// Push timing: instant (about 15 s after a change, edits in between are
	// combined) | batched (every BatchMinutes) | manual (only "Sync now").
	// Pulls happen on the Hardcover refresh (quick every 30 min).
	Push         string `json:"push"`
	BatchMinutes int    `json:"batchMinutes"`

	// AddToHardcover: a linked library book that is not on any Hardcover
	// shelf is added there (as want-to-read, or with its status here).
	// Taking it off the Hardcover shelves later is respected.
	AddToHardcover bool `json:"addToHardcover"`

	// What to do with books on only one side: list (shown on the sync page)
	// | ignore.
	HardcoverOnly string `json:"hardcoverOnly"` // on Hardcover shelves, not in the library
	LibraryOnly   string `json:"libraryOnly"`   // in the library, not found on Hardcover
}

// DefaultSyncSettings are the proposed defaults (owner, 2026-12-15:
// status both ways; progress only from here (Kobo) to Hardcover).
func DefaultSyncSettings() SyncSettings {
	return SyncSettings{
		Enabled:             false,
		Status:              DirBoth,
		Progress:            DirTo,
		Rating:              DirBoth,
		Dates:               DirBoth,
		Lists:               DirOff,
		StatusFromHardcover: "all",
		Conflicts:           "newest",
		Push:                "instant",
		BatchMinutes:        30,
		AddToHardcover:      true,
		HardcoverOnly:       "list",
		LibraryOnly:         "list",
	}
}

// Validate checks every value; the error names the bad one.
func (s SyncSettings) Validate() error {
	dirs := []string{DirBoth, DirTo, DirFrom, DirOff}
	// Progress comes only from the Kobo (owner, 2026-12-16): it can go to
	// Hardcover, never come from it.
	if !slices.Contains([]string{DirTo, DirOff}, s.Progress) {
		return fmt.Errorf("progress: %q is not one of [%s %s] (progress comes only from the Kobo)", s.Progress, DirTo, DirOff)
	}
	for name, v := range map[string]string{"status": s.Status, "rating": s.Rating, "dates": s.Dates, "lists": s.Lists} {
		if !slices.Contains(dirs, v) {
			return fmt.Errorf("%s: %q is not one of %v", name, v, dirs)
		}
	}
	check := func(name, v string, ok ...string) error {
		if !slices.Contains(ok, v) {
			return fmt.Errorf("%s: %q is not one of %v", name, v, ok)
		}
		return nil
	}
	for _, err := range []error{
		check("statusFromHardcover", s.StatusFromHardcover, "all", "readOnly"),
		check("conflicts", s.Conflicts, "newest", "hardcover", "library", "ask"),
		check("push", s.Push, "instant", "batched", "manual"),
		check("hardcoverOnly", s.HardcoverOnly, "list", "ignore"),
		check("libraryOnly", s.LibraryOnly, "list", "ignore"),
	} {
		if err != nil {
			return err
		}
	}
	if s.BatchMinutes < 5 || s.BatchMinutes > 24*60 {
		return fmt.Errorf("batchMinutes: %d is not between 5 and 1440", s.BatchMinutes)
	}
	return nil
}

// direction of one sync field (status, progress, rating, started, finished).
func (s SyncSettings) direction(field string) string {
	switch field {
	case "status":
		return s.Status
	case "progress":
		return s.Progress
	case "rating":
		return s.Rating
	case "started", "finished":
		return s.Dates
	}
	return DirOff
}

// SyncSettings returns the stored rules (defaults for anything unset).
func (s *Service) SyncSettings(ctx context.Context) (SyncSettings, error) {
	st := DefaultSyncSettings()
	v, err := s.setting(ctx, keySync)
	if err != nil || v == "" {
		return st, err
	}
	if err := json.Unmarshal([]byte(v), &st); err != nil {
		return DefaultSyncSettings(), nil
	}
	if st.Validate() != nil { // a value from an older version: fall back per field
		d := DefaultSyncSettings()
		fix := func(p *string, def string, ok ...string) {
			if !slices.Contains(ok, *p) {
				*p = def
			}
		}
		dirs := []string{DirBoth, DirTo, DirFrom, DirOff}
		fix(&st.Status, d.Status, dirs...)
		switch st.Progress {
		case DirBoth:
			st.Progress = DirTo
		case DirFrom:
			st.Progress = DirOff
		}
		fix(&st.Progress, d.Progress, DirTo, DirOff)
		fix(&st.Rating, d.Rating, dirs...)
		fix(&st.Dates, d.Dates, dirs...)
		fix(&st.Lists, d.Lists, dirs...)
		fix(&st.StatusFromHardcover, d.StatusFromHardcover, "all", "readOnly")
		fix(&st.Conflicts, d.Conflicts, "newest", "hardcover", "library", "ask")
		fix(&st.Push, d.Push, "instant", "batched", "manual")
		fix(&st.HardcoverOnly, d.HardcoverOnly, "list", "ignore")
		fix(&st.LibraryOnly, d.LibraryOnly, "list", "ignore")
		if st.BatchMinutes < 5 || st.BatchMinutes > 24*60 {
			st.BatchMinutes = d.BatchMinutes
		}
	}
	return st, nil
}

// SetSyncSettings stores new rules. Turning the sync on queues every linked
// book for a first comparison.
func (s *Service) SetSyncSettings(ctx context.Context, st SyncSettings) (SyncSettings, error) {
	if err := st.Validate(); err != nil {
		return st, fmt.Errorf("%w: %v", ErrBadSyncSettings, err)
	}
	old, err := s.SyncSettings(ctx)
	if err != nil {
		return st, err
	}
	b, _ := json.Marshal(st)
	if err := s.putSetting(ctx, keySync, string(b)); err != nil {
		return st, err
	}
	if st.Enabled && (!old.Enabled || old != st) {
		// New rules may change the outcome for any book: compare them all.
		if err := s.queueAllLinked(ctx); err != nil {
			return st, err
		}
	}
	s.publish(Event{What: "sync"})
	s.wake()
	return st, nil
}
