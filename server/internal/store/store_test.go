package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"bookserver/internal/store/dbq"
)

// Open migrates a new database and the basic list, search, status filter and job queries work.
func TestOpenMigrateAndList(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Now().UTC()
	_, err = s.W.ExecContext(ctx, `
		INSERT INTO series (id, name, sort_name) VALUES (1, 'Earthsea', 'Earthsea');
		INSERT INTO authors (id, name, sort_name) VALUES (1, 'Ursula K. Le Guin', 'Le Guin, Ursula K.');
		INSERT INTO books (id, uuid, title, sort_title, series_id, series_index, added_at, updated_at)
		VALUES (1, 'u1', 'A Wizard of Earthsea', 'Wizard of Earthsea, A', 1, 1, ?, ?),
		       (2, 'u2', 'The Tombs of Atuan', 'Tombs of Atuan, The', 1, 2, ?, ?);
		INSERT INTO book_authors (book_id, author_id) VALUES (1, 1), (2, 1);
		INSERT INTO reading_states (book_id, status, updated_at) VALUES (2, 'reading', ?);`,
		now, now, now.Add(time.Second), now.Add(time.Second), now)
	if err != nil {
		t.Fatal(err)
	}

	items, total, err := s.ListBooks(ctx, BookListQuery{Sort: "added", Desc: true})
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || items[0].ID != 2 || len(items[0].Authors) != 1 || items[0].Status != "reading" {
		t.Fatalf("unexpected list: total=%d items=%+v", total, items)
	}
	if !items[0].AddedAt.Equal(now.Add(time.Second)) {
		t.Fatalf("time round trip: got %v want %v", items[0].AddedAt, now.Add(time.Second))
	}

	items, total, err = s.ListBooks(ctx, BookListQuery{Q: "le guin wizard"})
	if err != nil || total != 1 || items[0].ID != 1 {
		t.Fatalf("search: %v %d %+v", err, total, items)
	}
	_, total, _ = s.ListBooks(ctx, BookListQuery{Status: "want"})
	if total != 1 {
		t.Fatalf("status filter: %d", total)
	}

	j, err := s.WQ.CreateJob(ctx, dbq.CreateJobParams{Kind: "demo", Params: "{}", CreatedAt: now})
	if err != nil || j.ID == 0 || j.Status != "queued" {
		t.Fatalf("create job: %v %+v", err, j)
	}
	got, err := s.RQ.ListJobsByStatus(ctx, dbq.ListJobsByStatusParams{Statuses: []string{"queued"}, Limit: 10})
	if err != nil || len(got) != 1 {
		t.Fatalf("list jobs: %v %d", err, len(got))
	}
}
