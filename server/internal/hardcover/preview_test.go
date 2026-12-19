package hardcover

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// The preview also lists what the sync does beside the field comparison: a
// waiting review (ownreview.go) and the one-time progress seed (seed.go).

// previewed returns the preview's lines for one book ("field direction
// from->to outcome") and fails if previewing changed or asked anything.
func (f *syncFixture) previewed(t *testing.T, id int64, change func(*SyncSettings)) []string {
	t.Helper()
	ctx := context.Background()
	st, err := f.svc.SyncSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(&st)
	}
	before, calls := f.snapshot(t), f.requests()
	items, err := f.svc.SyncPreview(ctx, &st)
	if err != nil {
		t.Fatal(err)
	}
	if after := f.snapshot(t); after != before {
		t.Errorf("preview wrote to the database:\n before %s\n after  %s", before, after)
	}
	if n := f.requests(); n != calls {
		t.Errorf("preview sent %d requests to Hardcover", n-calls)
	}
	out := []string{}
	for _, c := range items {
		if c.BookID == id {
			out = append(out, strings.Join([]string{c.Field, c.Direction, c.From + "->" + c.To, c.Outcome}, " "))
		}
	}
	return out
}

func wantLines(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got  %q\n want %q", what, got, want)
	}
}

// BS-15: the preview said "Library and Hardcover agree" while a review
// waited or a progress seed was due. Now it lists both, and the sync then
// does what it listed.
func TestPreviewListsWaitingReviewAndSeed(t *testing.T) {
	f := newSyncFixture(t)
	f.finished(t, 1, 100)
	f.save(t, 1, ReviewInput{Rating: 4})
	f.drain(t)
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Waiting review."})
	// Book 2 agrees, but has no progress here and 40 % on Hardcover.
	f.linked(t, 2, 200, 200)
	f.setLocal(t, 2, libState{status: "reading"}, t0)
	f.agreed(t, 2, 200, kv{"status": "reading", "progress": "", "rating": "", "started": "", "finished": ""})
	f.shelve(t, 200, hcEntry{status: 2, pages: ptr(80), at: t0})

	wantLines(t, "review", f.previewed(t, 1, nil), "review toHardcover ->15 characters planned")
	wantLines(t, "seed", f.previewed(t, 2, nil), "progress fromHardcover ->40 planned")

	f.syncNow(t, 1)
	f.syncNow(t, 2)
	if ub := f.remote(100); ub.Review != "Waiting review." {
		t.Errorf("review on Hardcover: %q", ub.Review)
	}
	if r := f.lib(t, 2); r.progress.Float64 != 0.4 {
		t.Errorf("progress here: %v, want 0.4", r.progress)
	}
	wantLines(t, "review after the sync", f.previewed(t, 1, nil))
	wantLines(t, "seed after the sync", f.previewed(t, 2, nil))
}

// A review goes out in the same sync that puts its book on Hardcover, but
// not while the rules keep the book off the shelves.
func TestPreviewReviewOfBookNotOnHardcover(t *testing.T) {
	f := newSyncFixture(t)
	f.finished(t, 1, 100)
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Waiting review."})
	line := "review toHardcover ->15 characters planned"
	if got := f.previewed(t, 1, nil); !slices.Contains(got, line) {
		t.Errorf("preview: %q", got)
	}
	off := f.previewed(t, 1, func(s *SyncSettings) { s.AddToHardcover = false })
	if slices.ContainsFunc(off, func(l string) bool { return strings.HasPrefix(l, "review") }) {
		t.Errorf("preview with adding off: %q", off)
	}
	f.syncNow(t, 1)
	if ub := f.remote(100); ub == nil || ub.Review != "Waiting review." {
		t.Errorf("on Hardcover: %+v", ub)
	}
}

// Reviews follow the rating's direction rule, in the preview as in the sync.
func TestPreviewReviewFollowsDirection(t *testing.T) {
	for _, dir := range []string{DirBoth, DirTo, DirFrom, DirOff} {
		t.Run(dir, func(t *testing.T) {
			f := newSyncFixture(t)
			f.finished(t, 1, 100)
			f.save(t, 1, ReviewInput{Rating: 4})
			f.drain(t)
			f.save(t, 1, ReviewInput{Rating: 4, Text: "Waiting review."})
			got := f.previewed(t, 1, func(s *SyncSettings) { s.Rating = dir })
			f.rules(t, func(s *SyncSettings) { s.Rating = dir })
			f.syncNow(t, 1)
			sent := f.remote(100).Review != ""
			if allowed := dir == DirBoth || dir == DirTo; sent != allowed || (len(got) == 1) != allowed {
				t.Errorf("previewed %q, sent %v, allowed %v", got, sent, allowed)
			}
		})
	}
}

// A review that changed on Hardcover (as last fetched) is not sent: the sync
// asks, and the preview says so.
func TestPreviewReviewConflict(t *testing.T) {
	f := newSyncFixture(t)
	f.finished(t, 1, 100)
	f.save(t, 1, ReviewInput{Rating: 4})
	f.drain(t)
	f.save(t, 1, ReviewInput{Rating: 4, Text: "Waiting review."})
	f.onHardcover(100, func(ub *fakeUB) { ub.Review = "Written there." })
	execSQL(t, f.st, `UPDATE hc_user_books SET review = 'Written there.' WHERE hc_book_id = 100`)
	wantLines(t, "preview", f.previewed(t, 1, nil), "review none 14 characters->15 characters conflict")
	f.syncNow(t, 1)
	if o := f.own(t, 1); o.State != ReviewConflict {
		t.Errorf("after the sync: %+v", o)
	}
	if ub := f.remote(100); ub.Review != "Written there." {
		t.Errorf("on Hardcover: %q", ub.Review)
	}
}

// The seed may become due through the status taken over in the same sync,
// also for a reread, and is not listed when the sync would not take it.
func TestPreviewSeedMatchesSync(t *testing.T) {
	reading := hcEntry{status: 2, pages: ptr(80), at: t0.Add(time.Hour)}
	line := "progress fromHardcover ->40 planned"
	cases := []struct {
		name  string
		setup func(f *syncFixture)
		rule  func(*SyncSettings)
		due   bool
	}{
		{"first link", func(f *syncFixture) { f.shelve(t, 100, reading) }, nil, true},
		{"reread on Hardcover", func(f *syncFixture) {
			f.shelve(t, 100, reading)
			f.setLocal(t, 1, libState{status: "read", progress: ptr(1.0)}, t0)
			f.agreed(t, 1, 100, kv{"status": "read", "rating": "", "started": "", "finished": ""})
		}, nil, true},
		{"status not taken over", func(f *syncFixture) { f.shelve(t, 100, reading) },
			func(s *SyncSettings) { s.StatusFromHardcover = "readOnly" }, false},
		{"a Kobo reported progress", func(f *syncFixture) {
			f.shelve(t, 100, reading)
			f.setLocal(t, 1, libState{status: "reading"}, t0)
			execSQL(t, f.st, `INSERT INTO kobo_reading (book_id, status, progress_percent, last_modified) VALUES (1, 'Reading', 3, ?)`, t0)
		}, nil, false},
		{"taken over before", func(f *syncFixture) {
			f.shelve(t, 100, reading)
			f.setLocal(t, 1, libState{status: "reading"}, t0)
			execSQL(t, f.st, `UPDATE reading_states SET progress_seeded_at = ? WHERE book_id = 1`, t0)
		}, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newSyncFixture(t)
			f.linked(t, 1, 100, 200)
			c.setup(f)
			if c.rule != nil {
				f.rules(t, c.rule)
			}
			var progress []string
			for _, l := range f.previewed(t, 1, nil) {
				if strings.HasPrefix(l, "progress") {
					progress = append(progress, l)
				}
			}
			f.syncNow(t, 1)
			taken := f.lib(t, 1).progress.Float64 == 0.4
			if taken != c.due {
				t.Errorf("the sync took progress over: %v, want %v", taken, c.due)
			}
			if c.due {
				wantLines(t, "preview", progress, line)
			} else if slices.Contains(progress, line) {
				t.Errorf("preview lists a seed the sync does not take: %q", progress)
			}
		})
	}
}

// With progress off nothing is taken over from Hardcover (owner,
// 2026-12-19): the preview does not list the seed and the sync does not do
// it, whether it is due at once or through the status taken over in the same
// sync. Turning progress on again makes it due again.
func TestSeedFollowsProgressRule(t *testing.T) {
	line := "progress fromHardcover ->40 planned"
	off := func(s *SyncSettings) { s.Progress = DirOff }
	cases := []struct {
		name  string
		setup func(f *syncFixture)
	}{
		{"due at once", func(f *syncFixture) {
			f.setLocal(t, 1, libState{status: "reading"}, t0)
			f.agreed(t, 1, 100, kv{"status": "reading", "progress": "", "rating": "", "started": "", "finished": ""})
		}},
		{"due after the status is taken over", func(f *syncFixture) {}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newSyncFixture(t)
			f.linked(t, 1, 100, 200)
			f.shelve(t, 100, hcEntry{status: 2, pages: ptr(80), at: t0.Add(time.Hour)})
			c.setup(f)
			// Due while progress is on, so the checks below mean something.
			if got := f.previewed(t, 1, nil); !slices.Contains(got, line) {
				t.Fatalf("preview with progress on: %q", got)
			}
			noProgress := func(what string, got []string) {
				t.Helper()
				if slices.ContainsFunc(got, func(l string) bool { return strings.HasPrefix(l, "progress") }) {
					t.Errorf("%s: %q", what, got)
				}
			}
			noProgress("preview of progress off", f.previewed(t, 1, off))
			f.rules(t, off)
			noProgress("preview with progress off", f.previewed(t, 1, nil))

			f.syncNow(t, 1)
			if r := f.lib(t, 1); r.status != "reading" || r.progress.Valid {
				t.Errorf("after the sync: %s %v, want reading without progress", r.status, r.progress)
			}
			if s := f.seedOf(t, 1); s.seed.Valid || s.seededAt.Valid {
				t.Errorf("seeded with progress off: %+v", s)
			}

			f.rules(t, func(s *SyncSettings) { s.Progress = DirTo })
			wantLines(t, "preview with progress on again", f.previewed(t, 1, nil), line)
			f.syncNow(t, 1)
			if r := f.lib(t, 1); r.progress.Float64 != 0.4 {
				t.Errorf("progress on again: %v, want 0.4", r.progress)
			}
		})
	}
}
