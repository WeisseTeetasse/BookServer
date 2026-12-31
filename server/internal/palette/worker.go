package palette

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"log/slog"
	"os"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/events"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// MaxColors is how many colours a palette holds at most.
const MaxColors = 5

// Worker keeps cover palettes up to date: at start it fills in any that are
// missing, and after each `library` event it looks again. Palettes are small
// and quick (a few ms per cover from the thumbnail), so this runs quietly in
// the background rather than as a visible job. Books it updates are announced
// with a `library` "updated" event, so UIs refetch them.
type Worker struct {
	Store  *store.Store
	Events *events.Broker
	Paths  config.Paths
}

type libraryEvent struct {
	Action string `json:"action"`
}

// Run blocks until ctx ends.
func (w Worker) Run(ctx context.Context) {
	kick := make(chan struct{}, 1)
	poke := func() {
		select {
		case kick <- struct{}{}:
		default:
		}
	}
	go w.listen(ctx, poke)
	poke()
	for {
		select {
		case <-ctx.Done():
			return
		case <-kick:
		}
		// Let a burst of imports settle before scanning.
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
		if err := w.fill(ctx); err != nil && ctx.Err() == nil {
			slog.Error("Could not work out the cover colours of new books", "code", "PAL-901", "err", err)
		}
	}
}

func (w Worker) listen(ctx context.Context, poke func()) {
	for ctx.Err() == nil {
		_, _, ch, cancel := w.Events.Subscribe(0)
		for open := true; open; {
			select {
			case <-ctx.Done():
				cancel()
				return
			case ev, ok := <-ch:
				if !ok {
					open = false // fell behind and was dropped; subscribe again and rescan
					poke()
					break
				}
				var le libraryEvent
				if ev.Name == "library" && json.Unmarshal(ev.Data, &le) == nil && le.Action != "removed" {
					poke()
				}
			}
		}
		cancel()
	}
}

// fill computes every missing palette, in batches.
func (w Worker) fill(ctx context.Context) error {
	for ctx.Err() == nil {
		rows, err := w.Store.RQ.BooksMissingPalette(ctx, 100)
		if err != nil || len(rows) == 0 {
			return err
		}
		var done []int64
		for _, r := range rows {
			colors, accent := FromFile(w.Paths.CoverPath(r.Uuid, "thumb"))
			if colors == nil {
				colors = []string{} // unreadable cover: store empty so we don't retry forever
			}
			js, _ := json.Marshal(colors)
			if err := w.Store.WQ.UpsertPalette(ctx, dbq.UpsertPaletteParams{BookID: r.ID, CoverVersion: r.CoverVersion, Colors: string(js), Accent: sql.NullString{String: accent, Valid: true}}); err != nil {
				return err
			}
			done = append(done, r.ID)
		}
		slog.Debug(fmt.Sprintf("Worked out the cover colours of %d book(s).", len(done)), "code", "PAL-100")
		w.Events.Publish("library", map[string]any{"action": "updated", "bookIds": done})
	}
	return ctx.Err()
}

// FromFile reads an image file and returns its palette and accent, or nil and
// "" if it cannot be read.
func FromFile(path string) (colors []string, accent string) {
	f, err := os.Open(path)
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		slog.Warn("Could not read a cover image to work out its colours", "code", "PAL-210", "file", path, "err", err)
		return nil, ""
	}
	return FromImage(img, MaxColors), Accent(img)
}

// Decode turns a stored palette (JSON) into colours; bad data gives nil.
func Decode(js string) []string {
	var c []string
	if json.Unmarshal([]byte(js), &c) != nil {
		return nil
	}
	return c
}
