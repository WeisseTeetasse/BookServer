package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"
)

func metaStore(t *testing.T) (*Store, time.Time) {
	t.Helper()
	ctx := context.Background()
	s := openTest(t)
	at := time.Date(2026, 2, 1, 8, 0, 0, 0, time.UTC)
	_, err := s.W.ExecContext(ctx, `
		INSERT INTO series (id, name, sort_name) VALUES (1, 'Saga', 'Saga');
		INSERT INTO authors (id, name, sort_name) VALUES (1, 'Second Writer', 'Writer, Second'), (2, 'First Writer', 'Writer, First');
		INSERT INTO books (id, uuid, title, sort_title, subtitle, description, language, publisher, published_date, isbn,
		                   series_id, series_index, cover_version, added_at, updated_at) VALUES
			(1, 'u1', 'Full', 'Full', 'Sub', '<p>d</p>', 'en', 'Pub', '2001', '9780000000001', 1, 2.5, 3, ?1, ?2),
			(2, 'u2', 'Bare', 'Bare', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, 0, ?1, ?1);
		INSERT INTO book_authors (book_id, author_id, position) VALUES (1, 1, 1), (1, 2, 0);
		INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES
			(1, 'epub', 'books/u1/Full.epub', 100, 'e1', ?1), (1, 'kepub', 'books/u1/Full.kepub.epub', 120, 'k1', ?1),
			(2, 'epub', 'books/u2/Bare.epub', 50, 'e2', ?1);
		INSERT INTO kepub_status (book_id, source_sha256, meta_hash, converter, error, updated_at) VALUES (1, 'e1', 'm1', 'v1', NULL, ?1);
		INSERT INTO reading_states (book_id, status, progress, started_at, updated_at) VALUES (1, 'reading', 0.25, ?1, ?2);`,
		at, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return s, at
}

// LoadBookMeta returns the given books in id order (missing ones left
// out), with authors in their order, files by format, the KEPUB status
// (nil when never converted) and the reading state ("want" without a row),
// also for more ids than one query takes.
func TestLoadBookMeta(t *testing.T) {
	s, at := metaStore(t)
	ctx := context.Background()
	ms, err := s.LoadBookMeta(ctx, []int64{2, 99, 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 || ms[0].ID != 1 || ms[1].ID != 2 {
		t.Fatalf("books %+v", ms)
	}
	full, bare := ms[0], ms[1]
	if full.Title != "Full" || full.Subtitle != "Sub" || full.Language != "en" || full.Publisher != "Pub" ||
		full.PublishedDate != "2001" || full.ISBN != "9780000000001" || full.Series != "Saga" ||
		full.SeriesIndex.Float64 != 2.5 || full.CoverVersion != 3 || !full.AddedAt.Equal(at) || !full.UpdatedAt.Equal(at.Add(time.Hour)) {
		t.Fatalf("full: %+v", full)
	}
	if len(full.Authors) != 2 || full.Authors[0] != (MetaAuthor{"First Writer", "Writer, First"}) || full.Authors[1].Name != "Second Writer" {
		t.Fatalf("authors in order: %+v", full.Authors)
	}
	if full.Files["epub"] != (MetaFile{"books/u1/Full.epub", 100, "e1"}) || full.Files["kepub"].Path != "books/u1/Full.kepub.epub" {
		t.Fatalf("files: %+v", full.Files)
	}
	if full.Kepub == nil || *full.Kepub != (KepubStatus{SourceSHA256: "e1", MetaHash: "m1", Converter: "v1"}) {
		t.Fatalf("kepub status: %+v", full.Kepub)
	}
	if full.Reading.Status != "reading" || full.Reading.Progress.Float64 != 0.25 || !full.Reading.StartedAt.Time.Equal(at) {
		t.Fatalf("reading: %+v", full.Reading)
	}
	if bare.Kepub != nil || bare.Reading.Status != "want" || bare.Reading.UpdatedAt.Valid || len(bare.Authors) != 0 ||
		bare.Series != "" || bare.SeriesIndex.Valid || len(bare.Files) != 1 {
		t.Fatalf("bare: %+v", bare)
	}

	many := make([]int64, 0, 1200)
	for i := int64(1200); i >= 1; i-- {
		many = append(many, i)
	}
	ms, err = s.LoadBookMeta(ctx, many)
	if err != nil || len(ms) != 2 || ms[0].ID != 1 || ms[1].ID != 2 {
		t.Fatalf("1200 ids: %+v %v", ms, err)
	}
	if ms, err = s.LoadBookMeta(ctx, nil); err != nil || len(ms) != 0 {
		t.Fatalf("no ids: %+v %v", ms, err)
	}
}

// LoadBookMeta returns books in id order also when the ids come unsorted
// and span more than one query (its doc comment: "in id order").
func TestLoadBookMetaOrderAcrossChunks(t *testing.T) {
	s, _ := metaStore(t)
	ids := []int64{2}
	for i := int64(1000); i < 1500; i++ {
		ids = append(ids, i) // not in the library
	}
	ids = append(ids, 1)
	ms, err := s.LoadBookMeta(context.Background(), ids)
	if err != nil || len(ms) != 2 {
		t.Fatalf("%+v %v", ms, err)
	}
	if ms[0].ID != 1 || ms[1].ID != 2 {
		t.Fatalf("order %d, %d; want 1, 2", ms[0].ID, ms[1].ID)
	}
}

// SetKepub records a conversion and hands back the KEPUB file it replaced;
// SetKepubFailed drops the KEPUB and keeps why; both refuse a missing book.
func TestSetKepub(t *testing.T) {
	s, at := metaStore(t)
	ctx := context.Background()
	later := at.Add(24 * time.Hour)
	old, err := s.SetKepub(ctx, 1, MetaFile{"books/u1/New.kepub.epub", 130, "k2"}, KepubStatus{SourceSHA256: "e1", MetaHash: "m2", Converter: "v2"}, later)
	if err != nil || old != "books/u1/Full.kepub.epub" {
		t.Fatalf("replaced %q %v", old, err)
	}
	old, err = s.SetKepub(ctx, 1, MetaFile{"books/u1/New.kepub.epub", 131, "k3"}, KepubStatus{SourceSHA256: "e1", MetaHash: "m3", Converter: "v2"}, later)
	if err != nil || old != "" {
		t.Fatalf("same path again: %q %v", old, err)
	}
	ms, _ := s.LoadBookMeta(ctx, []int64{1})
	if f := ms[0].Files["kepub"]; f != (MetaFile{"books/u1/New.kepub.epub", 131, "k3"}) || ms[0].Kepub.MetaHash != "m3" || ms[0].Kepub.Error != "" {
		t.Fatalf("after SetKepub: %+v %+v", ms[0].Files, ms[0].Kepub)
	}
	old, err = s.SetKepub(ctx, 2, MetaFile{"books/u2/Bare.kepub.epub", 60, "k4"}, KepubStatus{SourceSHA256: "e2"}, later)
	if err != nil || old != "" {
		t.Fatalf("first KEPUB: %q %v", old, err)
	}

	dropped, err := s.SetKepubFailed(ctx, 1, KepubStatus{SourceSHA256: "e1", MetaHash: "m4", Converter: "v2", Error: "broken"}, later)
	if err != nil || dropped != "books/u1/New.kepub.epub" {
		t.Fatalf("dropped %q %v", dropped, err)
	}
	ms, _ = s.LoadBookMeta(ctx, []int64{1})
	if _, ok := ms[0].Files["kepub"]; ok || ms[0].Kepub == nil || ms[0].Kepub.Error != "broken" || ms[0].Files["epub"].Path == "" {
		t.Fatalf("after failure: %+v %+v", ms[0].Files, ms[0].Kepub)
	}
	if dropped, err = s.SetKepubFailed(ctx, 1, KepubStatus{SourceSHA256: "e1", Error: "again"}, later); err != nil || dropped != "" {
		t.Fatalf("failing again: %q %v", dropped, err)
	}
	if _, err := s.SetKepub(ctx, 99, MetaFile{Path: "x"}, KepubStatus{}, later); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("SetKepub missing book: %v", err)
	}
	if _, err := s.SetKepubFailed(ctx, 99, KepubStatus{}, later); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("SetKepubFailed missing book: %v", err)
	}
	ids, _ := s.BookIDs(ctx)
	if !slices.Equal(ids, []int64{1, 2}) {
		t.Fatalf("book ids %v", ids)
	}
}

func TestSetKepubReplacedSource(t *testing.T) {
	s, at := metaStore(t)
	ctx := t.Context()
	st := KepubStatus{SourceSHA256: "previous"}
	if _, err := s.SetKepub(ctx, 1, MetaFile{Path: "stale"}, st, at); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	st.Error = "old failure"
	if _, err := s.SetKepubFailed(ctx, 1, st, at); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	b, err := s.LoadBookMeta(ctx, []int64{1})
	if err != nil || len(b) != 1 || b[0].Kepub == nil || b[0].Kepub.SourceSHA256 != "e1" || b[0].Files["kepub"].SHA256 != "k1" {
		t.Fatalf("current KEPUB changed: %v %v", b, err)
	}
}
