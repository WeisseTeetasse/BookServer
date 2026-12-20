package hardcover

import (
	"database/sql"
	"strings"
	"testing"
	"time"
)

// Pure tests of the two-way sync rules (docs/hardcover.md, "Two-way sync"):
// plan() per field and direction, the settings and their defaults, and the
// small value helpers the comparison relies on.

// t0 is a fixed instant for "newest change wins" cases.
var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// at returns r with Hardcover's change time and the library's per-field
// change times set.
func withTimes(r syncRow, remote time.Time, local map[string]time.Time) syncRow {
	r.RemoteAt = remote
	for f, v := range local {
		r.ChangedAt[f] = v
	}
	return r
}

type planCase struct {
	name string
	r    syncRow
	st   func(*SyncSettings)
	want string
}

func runPlanCases(t *testing.T, cases []planCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := DefaultSyncSettings()
			s.Enabled = true
			if c.st != nil {
				c.st(&s)
			}
			if got := changes(plan(c.r, s)); got != c.want {
				t.Errorf("\n got  %q\n want %q", got, c.want)
			}
		})
	}
}

type kv = map[string]string

// Status, rating and dates sync both ways by default; each field follows its own direction setting.
func TestPlanDirectionsPerField(t *testing.T) {
	startedHere := row(kv{"status": "reading", "started": "2026-12-03"}, kv{"status": "reading", "started": "2026-12-01"},
		kv{"status": "reading", "started": "2026-12-01"})
	finishedThere := row(kv{"status": "read", "progress": "100", "started": "2026-12-01", "finished": "2026-12-10"},
		kv{"status": "read", "progress": "100", "started": "2026-12-01", "finished": "2026-12-12"},
		kv{"status": "read", "progress": "100", "started": "2026-12-01", "finished": "2026-12-10"})
	runPlanCases(t, []planCase{
		{"status changed here goes to Hardcover",
			row(kv{"status": "read"}, kv{"status": "reading"}, kv{"status": "reading"}), nil,
			"status toHardcover reading->read planned"},
		{"status changed on Hardcover comes here",
			row(kv{"status": "reading"}, kv{"status": "dnf"}, kv{"status": "reading"}), nil,
			"status fromHardcover reading->dnf planned"},
		{"status toHardcover only: Hardcover's change is not taken",
			row(kv{"status": "reading"}, kv{"status": "dnf"}, kv{"status": "reading"}),
			func(s *SyncSettings) { s.Status = DirTo }, ""},
		{"status fromHardcover only: the library's change is not sent",
			row(kv{"status": "read"}, kv{"status": "reading"}, kv{"status": "reading"}),
			func(s *SyncSettings) { s.Status = DirFrom }, ""},
		{"status off",
			row(kv{"status": "read"}, kv{"status": "dnf"}, kv{"status": "reading"}),
			func(s *SyncSettings) { s.Status = DirOff }, ""},
		{"readOnly still takes read from Hardcover",
			row(kv{"status": "reading"}, kv{"status": "read"}, kv{"status": "reading"}),
			func(s *SyncSettings) { s.StatusFromHardcover = "readOnly" },
			"status fromHardcover reading->read planned"},
		{"readOnly still sends the library's status",
			row(kv{"status": "dnf"}, kv{"status": "reading"}, kv{"status": "reading"}),
			func(s *SyncSettings) { s.StatusFromHardcover = "readOnly" },
			"status toHardcover reading->dnf planned"},
		{"readOnly: other statuses from Hardcover are not taken",
			row(kv{"status": "reading"}, kv{"status": "dnf"}, kv{"status": "reading"}),
			func(s *SyncSettings) { s.StatusFromHardcover = "readOnly" }, ""},
		{"first comparison: want to read here yields to Hardcover's status",
			row(nil, kv{"status": "reading"}, nil), nil, "status fromHardcover want->reading planned"},

		{"rating changed here goes to Hardcover",
			row(kv{"rating": "4"}, kv{"status": "want", "rating": "3"}, kv{"status": "want", "rating": "3"}), nil,
			"rating toHardcover 3->4 planned"},
		{"rating changed on Hardcover comes here",
			row(kv{"rating": "3"}, kv{"status": "want", "rating": "4.5"}, kv{"status": "want", "rating": "3"}), nil,
			"rating fromHardcover 3->4.5 planned"},
		{"rating cleared on Hardcover is cleared here",
			row(kv{"rating": "3"}, kv{"status": "want"}, kv{"status": "want", "rating": "3"}), nil,
			"rating fromHardcover 3-> planned"},
		{"rating toHardcover only: Hardcover's rating is not taken",
			row(kv{"rating": "3"}, kv{"status": "want", "rating": "4.5"}, kv{"status": "want", "rating": "3"}),
			func(s *SyncSettings) { s.Rating = DirTo }, ""},
		{"rating off",
			row(kv{"rating": "4"}, kv{"status": "want"}, kv{"status": "want"}),
			func(s *SyncSettings) { s.Rating = DirOff }, ""},

		{"start date changed here goes to Hardcover", startedHere, nil,
			"started toHardcover 2026-12-01->2026-12-03 planned"},
		{"finish date changed on Hardcover comes here", finishedThere, nil,
			"finished fromHardcover 2026-12-10->2026-12-12 planned"},
		{"dates off", startedHere, func(s *SyncSettings) { s.Dates = DirOff }, ""},
		{"dates fromHardcover only: the library's date is not sent", startedHere,
			func(s *SyncSettings) { s.Dates = DirFrom }, ""},
		{"dates toHardcover only: Hardcover's date is not taken", finishedThere,
			func(s *SyncSettings) { s.Dates = DirTo }, ""},
	})
}

// Progress goes only library -> Hardcover, in whole percent; every percent counts, unless it is the same page of a short book.
func TestPlanProgressOneWay(t *testing.T) {
	bothChanged := row(kv{"status": "reading", "progress": "55"}, kv{"status": "reading", "progress": "70"},
		kv{"status": "reading", "progress": "40"})
	noPages := row(kv{"status": "read", "progress": "100"}, kv{"status": "reading", "progress": "40"},
		kv{"status": "reading", "progress": "40"})
	noPages.Pages = 0
	runPlanCases(t, []planCase{
		{"changed here goes to Hardcover",
			row(kv{"status": "reading", "progress": "55"}, kv{"status": "reading", "progress": "40"},
				kv{"status": "reading", "progress": "40"}), nil,
			"progress toHardcover 40->55 planned"},
		{"changed on both sides: the library's wins, even with conflicts = hardcover", bothChanged,
			func(s *SyncSettings) { s.Conflicts = "hardcover" }, "progress toHardcover 70->55 planned"},
		{"changed on both sides: no conflict to ask about", bothChanged,
			func(s *SyncSettings) { s.Conflicts = "ask" }, "progress toHardcover 70->55 planned"},
		{"changed on both sides, Hardcover newer: still the library's",
			withTimes(bothChanged, t0.Add(time.Hour), map[string]time.Time{"progress": t0}), nil,
			"progress toHardcover 70->55 planned"},
		{"two percent apart is a change",
			row(kv{"status": "reading", "progress": "42"}, kv{"status": "reading", "progress": "40"},
				kv{"status": "reading", "progress": "40"}), nil,
			"progress toHardcover 40->42 planned"},
		{"one percent more is a change",
			row(kv{"status": "reading", "progress": "90"}, kv{"status": "reading", "progress": "89"},
				kv{"status": "reading", "progress": "89"}), nil,
			"progress toHardcover 89->90 planned"},
		{"one percent back is a change",
			row(kv{"status": "reading", "progress": "39"}, kv{"status": "reading", "progress": "40"},
				kv{"status": "reading", "progress": "40"}), nil,
			"progress toHardcover 40->39 planned"},
		{"the same page of a short book, rounded: no change",
			func() syncRow { // 34 % of 25 pages is page 9 (8.5), which Hardcover shows as 36 %
				r := row(kv{"status": "reading", "progress": "34"}, kv{"status": "reading", "progress": "36"},
					kv{"status": "reading", "progress": "20"})
				r.Pages, r.RemotePages = 25, 9
				return r
			}(), nil, ""},
		{"the next page of a short book is a change",
			func() syncRow {
				r := row(kv{"status": "reading", "progress": "40"}, kv{"status": "reading", "progress": "36"},
					kv{"status": "reading", "progress": "34"})
				r.Pages, r.RemotePages = 25, 9
				return r
			}(), nil, "progress toHardcover 36->40 planned"},
		{"progress off",
			row(kv{"status": "reading", "progress": "55"}, kv{"status": "reading", "progress": "40"},
				kv{"status": "reading", "progress": "40"}),
			func(s *SyncSettings) { s.Progress = DirOff }, ""},
		{"finished without a page count: 100 % still goes out", noPages, nil,
			"status toHardcover reading->read planned; progress toHardcover 40->100 planned"},
		{"changed only on Hardcover: never taken (the Kobo is the source)",
			row(kv{"status": "reading", "progress": "40"}, kv{"status": "reading", "progress": "70"},
				kv{"status": "reading", "progress": "40"}), nil, ""},
		{"no page count: the push finds another way (TestProgressWithoutPages)",
			func() syncRow {
				r := row(kv{"status": "reading", "progress": "40"}, kv{"status": "reading"}, kv{"status": "reading", "progress": ""})
				r.Pages = 0
				return r
			}(), nil, "progress toHardcover ->40 planned"},
	})
}

// Both sides changed a field: newest wins per field, or the rule's side, or "ask" leaves both as they are.
func TestPlanConflictRules(t *testing.T) {
	both := func() syncRow {
		return row(kv{"status": "reading", "rating": "4", "started": "2026-12-03"},
			kv{"status": "reading", "rating": "2", "started": "2026-12-02"},
			kv{"status": "reading", "rating": "3", "started": "2026-12-01"})
	}
	ratingOnly := func() syncRow {
		return row(kv{"rating": "4"}, kv{"status": "want", "rating": "2"}, kv{"status": "want", "rating": "3"})
	}
	open := ratingOnly()
	open.Conflicts["rating"] = conflictValues{"4", "2"}
	runPlanCases(t, []planCase{
		{"newest wins per field: rating newer here, start date newer on Hardcover",
			withTimes(both(), t0.Add(time.Hour), map[string]time.Time{"rating": t0.Add(2 * time.Hour), "started": t0}), nil,
			"rating toHardcover 2->4 planned; started fromHardcover 2026-12-03->2026-12-02 planned"},
		{"newest wins per field: rating newer on Hardcover, start date newer here",
			withTimes(both(), t0.Add(time.Hour), map[string]time.Time{"rating": t0, "started": t0.Add(2 * time.Hour)}), nil,
			"rating fromHardcover 4->2 planned; started toHardcover 2026-12-02->2026-12-03 planned"},
		{"rule hardcover", both(), func(s *SyncSettings) { s.Conflicts = "hardcover" },
			"rating fromHardcover 4->2 planned; started fromHardcover 2026-12-03->2026-12-02 planned"},
		{"rule library", both(), func(s *SyncSettings) { s.Conflicts = "library" },
			"rating toHardcover 2->4 planned; started toHardcover 2026-12-02->2026-12-03 planned"},
		{"rule ask: nothing moves", both(), func(s *SyncSettings) { s.Conflicts = "ask" },
			"rating none 2->4 conflict; started none 2026-12-02->2026-12-03 conflict"},
		{"an open conflict waits for the user, whatever the rule",
			withTimes(open, t0.Add(time.Hour), map[string]time.Time{"rating": t0}), nil,
			"rating none 2->4 conflict"},
		{"field only goes to Hardcover: the library's value wins",
			withTimes(ratingOnly(), t0.Add(time.Hour), map[string]time.Time{"rating": t0}),
			func(s *SyncSettings) { s.Rating = DirTo }, "rating toHardcover 2->4 planned"},
		{"field only comes from Hardcover: Hardcover's value wins",
			withTimes(ratingOnly(), t0, map[string]time.Time{"rating": t0.Add(time.Hour)}),
			func(s *SyncSettings) { s.Rating = DirFrom }, "rating fromHardcover 4->2 planned"},
		{"first comparison, both have a status: Hardcover newer",
			withTimes(row(kv{"status": "reading"}, kv{"status": "read"}, nil), t0.Add(time.Hour), map[string]time.Time{"status": t0}), nil,
			"status fromHardcover reading->read planned"},
		{"first comparison, both have a status: library newer",
			withTimes(row(kv{"status": "reading"}, kv{"status": "dnf"}, nil), t0, map[string]time.Time{"status": t0.Add(time.Hour)}), nil,
			"status toHardcover dnf->reading planned"},
	})
}

// Linked books are added to Hardcover when addToHardcover is on (else skipped); a removal on Hardcover is not undone.
func TestPlanAddingAndRemoval(t *testing.T) {
	reading := func() syncRow {
		return row(kv{"status": "reading", "progress": "40", "started": "2026-12-01"}, nil, nil)
	}
	runPlanCases(t, []planCase{
		{"a reading book goes to Hardcover with its values", reading(), nil,
			"status toHardcover ->reading planned; progress toHardcover ->40 planned; started toHardcover ->2026-12-01 planned"},
		{"a book you want to read goes to Hardcover as want", row(nil, nil, nil), nil, "status toHardcover ->want planned"},
		{"adding off: each field is listed as skipped", reading(), func(s *SyncSettings) { s.AddToHardcover = false },
			"status toHardcover ->reading skipped; progress toHardcover ->40 skipped; started toHardcover ->2026-12-01 skipped"},
		{"removed on Hardcover since the last sync: taken as a removal",
			row(nil, nil, kv{"status": "want"}), nil, "status fromHardcover want-> planned"},
		{"removal already agreed: want is not added again",
			row(nil, nil, kv{"status": ""}), nil, ""},
	})
}

// A book taken off Hardcover goes back when its status changes here after
// the removal (newest change wins, owner 2026-12-17), with its values as on
// a first comparison; other changes, or older ones, leave it off.
func TestPlanReAddAfterRemoval(t *testing.T) {
	removed := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	off := func(statusAt, progressAt time.Time) syncRow {
		r := row(kv{"status": "read", "progress": "100", "started": "2026-12-01", "finished": "2026-12-12"}, nil,
			kv{"status": "", "progress": "40", "started": "2026-12-01", "finished": ""})
		r.RemovedAt = removed
		r.ChangedAt["status"], r.ChangedAt["progress"] = statusAt, progressAt
		return r
	}
	runPlanCases(t, []planCase{
		{"status changed here after the removal: added back with its values",
			off(removed.Add(time.Hour), removed.Add(time.Hour)), nil,
			"status toHardcover ->read planned; progress toHardcover ->100 planned; started toHardcover ->2026-12-01 planned; finished toHardcover ->2026-12-12 planned"},
		{"status changed before the removal: stays off", off(removed.Add(-time.Hour), removed.Add(-time.Hour)), nil, ""},
		{"only progress changed since: stays off", off(removed.Add(-time.Hour), removed.Add(time.Hour)), nil, ""},
		{"added back, but adding is off: listed as skipped", off(removed.Add(time.Hour), removed), func(s *SyncSettings) { s.AddToHardcover = false },
			"status toHardcover ->read skipped; progress toHardcover ->100 skipped; started toHardcover ->2026-12-01 skipped; finished toHardcover ->2026-12-12 skipped"},
	})
}

// Hardcover status ids 1-6 in library terms: paused counts as reading, ignored as not on a shelf.
func TestHardcoverStatusMapping(t *testing.T) {
	for in, want := range map[string]string{"paused": "reading", "ignored": "", "want": "want", "reading": "reading", "read": "read", "dnf": "dnf"} {
		if got := remoteStatus(in); got != want {
			t.Errorf("remoteStatus(%q) = %q, want %q", in, got, want)
		}
	}
	for name, id := range map[string]int{"want": 1, "reading": 2, "read": 3, "paused": 4, "dnf": 5, "ignored": 6, "unread": 0, "": 0} {
		if got := StatusID(name); got != id {
			t.Errorf("StatusID(%q) = %d, want %d", name, got, id)
		}
	}
}

// Progress is compared and sent in whole percent, rounded half up.
func TestProgressPercentRoundsHalfUp(t *testing.T) {
	for _, c := range []struct {
		pct  float64 // what the Kobo reports
		want string
	}{
		{40.4, "40"}, {40.5, "41"}, {99.4, "99"}, {99.5, "100"}, {0.5, "1"}, {12.5, "13"},
		{14.5, "15"}, {28.5, "29"}, {57.5, "58"}, {100, "100"}, {0, "0"},
	} {
		if got := pctStr(sql.NullFloat64{Float64: c.pct / 100, Valid: true}); got != c.want {
			t.Errorf("%v %% -> %q, want %q", c.pct, got, c.want)
		}
	}
	if got := pctStr(sql.NullFloat64{}); got != "" {
		t.Errorf("no progress -> %q", got)
	}
}

// Values compare in library terms: progress in whole percent, ratings in half stars, dates as YYYY-MM-DD.
func TestSameValue(t *testing.T) {
	for _, c := range []struct {
		field, a, b string
		same        bool
	}{
		{"progress", "40", "40", true},
		{"progress", "40", "41", false},
		{"progress", "40", "42", false},
		{"progress", "", "0", false},
		{"rating", "4", "4.0", true},
		{"rating", "4", "4.5", false},
		{"started", "2026-12-01", "2026-12-01", true},
		{"started", "2026-12-01", "2026-12-02", false},
		{"status", "reading", "read", false},
	} {
		if got := same(c.field, c.a, c.b); got != c.same {
			t.Errorf("same(%s, %q, %q) = %v", c.field, c.a, c.b, got)
		}
	}
	// Ratings are kept in half stars; no rating is "".
	for in, want := range map[float64]string{4: "4", 3.5: "3.5", 3.74: "3.5", 3.76: "4", 0: ""} {
		if got := ratingStr(sql.NullFloat64{Float64: in, Valid: true}); got != want {
			t.Errorf("ratingStr(%v) = %q, want %q", in, got, want)
		}
	}
}

// Sync defaults equal the docs/hardcover.md "Rules" table (sync off, progress to Hardcover only, newest wins, ...).
func TestDefaultSyncSettingsMatchDocs(t *testing.T) {
	d := DefaultSyncSettings()
	want := SyncSettings{
		Enabled: false, Status: DirBoth, Progress: DirTo, Rating: DirBoth, Dates: DirBoth, Lists: DirOff,
		StatusFromHardcover: "all", Conflicts: "newest", Push: "instant", BatchMinutes: d.BatchMinutes,
		AddToHardcover: true, HardcoverOnly: "list", LibraryOnly: "list",
	}
	if d != want {
		t.Fatalf("defaults\n got  %+v\n want %+v", d, want)
	}
	if err := d.Validate(); err != nil {
		t.Fatalf("defaults invalid: %v", err)
	}
}

// Validate rejects unknown values and names the bad field.
func TestSyncSettingsValidate(t *testing.T) {
	bad := []struct {
		field string
		set   func(*SyncSettings)
	}{
		{"status", func(s *SyncSettings) { s.Status = "sideways" }},
		{"rating", func(s *SyncSettings) { s.Rating = "" }},
		{"dates", func(s *SyncSettings) { s.Dates = "Both" }},
		{"lists", func(s *SyncSettings) { s.Lists = "yes" }},
		{"progress", func(s *SyncSettings) { s.Progress = "sideways" }},
		{"statusFromHardcover", func(s *SyncSettings) { s.StatusFromHardcover = "some" }},
		{"conflicts", func(s *SyncSettings) { s.Conflicts = "oldest" }},
		{"push", func(s *SyncSettings) { s.Push = "later" }},
		{"hardcoverOnly", func(s *SyncSettings) { s.HardcoverOnly = "add" }},
		{"libraryOnly", func(s *SyncSettings) { s.LibraryOnly = "remove" }},
		{"batchMinutes", func(s *SyncSettings) { s.BatchMinutes = 4 }},
		{"batchMinutes", func(s *SyncSettings) { s.BatchMinutes = 1441 }},
	}
	for _, c := range bad {
		s := DefaultSyncSettings()
		c.set(&s)
		err := s.Validate()
		if err == nil || !strings.Contains(err.Error(), c.field) {
			t.Errorf("%s: %v", c.field, err)
		}
	}
	good := []func(*SyncSettings){
		func(s *SyncSettings) { s.BatchMinutes = 5 },
		func(s *SyncSettings) { s.BatchMinutes = 1440 },
		func(s *SyncSettings) { s.Status, s.Rating, s.Dates, s.Lists = DirTo, DirFrom, DirOff, DirBoth },
		func(s *SyncSettings) {
			s.StatusFromHardcover, s.Conflicts, s.Push, s.HardcoverOnly, s.LibraryOnly = "readOnly", "ask", "manual", "ignore", "ignore"
		},
		func(s *SyncSettings) { s.Conflicts, s.Push = "hardcover", "batched" },
		func(s *SyncSettings) { s.Conflicts = "library" },
	}
	for i, set := range good {
		s := DefaultSyncSettings()
		set(&s)
		if err := s.Validate(); err != nil {
			t.Errorf("good %d: %v", i, err)
		}
	}
}

// Started and finished both follow the dates rule; unknown fields are off.
func TestSyncDirectionPerField(t *testing.T) {
	s := SyncSettings{Status: DirFrom, Progress: DirTo, Rating: DirOff, Dates: DirBoth}
	for f, want := range map[string]string{"status": DirFrom, "progress": DirTo, "rating": DirOff, "started": DirBoth, "finished": DirBoth, "lists": DirOff, "book": DirOff} {
		if got := s.direction(f); got != want {
			t.Errorf("direction(%s) = %s, want %s", f, got, want)
		}
	}
}

// Failed pushes are retried after 1 min, 5 min, 30 min, 2 h, then every 6 h.
func TestSyncBackoffSchedule(t *testing.T) {
	want := []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 6 * time.Hour, 6 * time.Hour}
	for i, w := range want {
		if got := backoff(i + 1); got != w {
			t.Errorf("attempt %d: %v, want %v", i+1, got, w)
		}
	}
}
