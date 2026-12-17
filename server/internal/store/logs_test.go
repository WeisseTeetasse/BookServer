package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

// ListLogs filters the stored log by level and up, areas, text (message,
// code or details, wildcards literal), book and job, pages with Before,
// returns newest first and caps the page size.
func TestListLogs(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	_, err := s.W.ExecContext(ctx, `INSERT INTO log_entries (id, at, level, area, code, message, book_id, job_id, details) VALUES
		(1, ?1, -4, 'kobo', 'KOB-101', 'Sent a cover.', 5, NULL, '{}'),
		(2, ?1, 0, 'import', 'IMP-110', 'Imported "Dune".', 5, 7, '{"file":"dune.epub"}'),
		(3, ?1, 4, 'import', 'IMP-210', 'Could not import "x".', NULL, 7, '{}'),
		(4, ?1, 8, 'server', 'SYS-900', 'Disk 100% full.', NULL, NULL, '{}'),
		(5, ?1, 0, 'kobo', 'KOB-110', 'Kobo synced.', NULL, NULL, '{"device":"2"}')`, at)
	if err != nil {
		t.Fatal(err)
	}
	ids := func(q LogQuery) []int64 {
		t.Helper()
		rows, err := s.ListLogs(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		out := []int64{}
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	for _, tc := range []struct {
		name string
		q    LogQuery
		want []int64
	}{
		{"debug and up, newest first", LogQuery{MinLevel: -4}, []int64{5, 4, 3, 2, 1}},
		{"info and up", LogQuery{}, []int64{5, 4, 3, 2}},
		{"warn and up", LogQuery{MinLevel: 4}, []int64{4, 3}},
		{"areas", LogQuery{MinLevel: -4, Areas: []string{"kobo", "server"}}, []int64{5, 4, 1}},
		{"text in message", LogQuery{Text: "dune"}, []int64{2}},
		{"text in code", LogQuery{Text: "imp-2"}, []int64{3}},
		{"text in details", LogQuery{Text: "device"}, []int64{5}},
		{"percent is literal", LogQuery{Text: "0%"}, []int64{4}},
		{"underscore is literal", LogQuery{Text: "_"}, []int64{}},
		{"book", LogQuery{MinLevel: -4, BookID: 5}, []int64{2, 1}},
		{"job", LogQuery{JobID: 7}, []int64{3, 2}},
		{"before", LogQuery{MinLevel: -4, Before: 3}, []int64{2, 1}},
		{"limit", LogQuery{MinLevel: -4, Limit: 2}, []int64{5, 4}},
	} {
		if got := ids(tc.q); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	rows, _ := s.ListLogs(ctx, LogQuery{BookID: 5, JobID: 7})
	if len(rows) != 1 || rows[0].Code != "IMP-110" || rows[0].Area != "import" || rows[0].Level != 0 ||
		!rows[0].At.Equal(at) || rows[0].Details != `{"file":"dune.epub"}` || rows[0].BookID.Int64 != 5 {
		t.Fatalf("row: %+v", rows)
	}

	// Page size: 200 when unset or above the 1000 maximum.
	if _, err := s.W.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 100 UNION ALL SELECT i + 1 FROM n WHERE i < 400)
		INSERT INTO log_entries (id, at, level, area, message) SELECT i, ?, 0, 'server', 'x' FROM n`, at); err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int{0, -1, 5000} {
		if n := len(ids(LogQuery{Limit: limit})); n != 200 {
			t.Errorf("limit %d: %d rows, want 200", limit, n)
		}
	}
	if n := len(ids(LogQuery{Limit: 1000})); n != 305 {
		t.Errorf("limit 1000: %d rows, want all 305", n)
	}
}
