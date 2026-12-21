package search

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"bookserver/internal/store"
	"bookserver/internal/store/storetest"
)

func seed(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	s, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	now := time.Now().UTC()
	_, err = s.W.ExecContext(ctx, `
		INSERT INTO series (id, name, sort_name) VALUES (1, 'Earthsea', 'Earthsea');
		INSERT INTO authors (id, name, sort_name) VALUES (1, 'Ursula K. Le Guin', 'Le Guin, Ursula K.'), (2, 'Charlotte Brontë', 'Brontë, Charlotte');
		INSERT INTO books (id, uuid, title, sort_title, series_id, series_index, isbn, added_at, updated_at) VALUES
			(1, 'u1', 'A Wizard of Earthsea', 'Wizard of Earthsea, A', 1, 1, '9780547773742', ?1, ?1),
			(2, 'u2', 'The Tombs of Atuan', 'Tombs of Atuan, The', 1, 2, NULL, ?1, ?1),
			(3, 'u3', 'Jane Eyre', 'Jane Eyre', NULL, NULL, NULL, ?1, ?1);
		INSERT INTO book_authors (book_id, author_id) VALUES (1, 1), (2, 1), (3, 2);
		INSERT INTO tags (id, name) VALUES (1, 'Gothic');
		INSERT INTO book_tags (book_id, tag_id) VALUES (3, 1);
		INSERT INTO shelves (id, name, kind, position, created_at, updated_at) VALUES (1, 'Comfort reads', 'manual', 0, ?1, ?1);`, now)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func titles(g Group) []string {
	var out []string
	for _, h := range g.Hits {
		switch {
		case h.Book != nil:
			out = append(out, h.Book.Title)
		case h.Author != nil:
			out = append(out, h.Author.Name)
		case h.Series != nil:
			out = append(out, h.Series.Name)
		case h.Shelf != nil:
			out = append(out, h.Shelf.Name)
		case h.Status != nil:
			out = append(out, h.Status.Status)
		case h.Setting != nil:
			out = append(out, h.Setting.Key)
		}
	}
	return out
}

func find(t *testing.T, svc *Service, q string) map[string][]string {
	t.Helper()
	res, err := svc.Search(context.Background(), q, "", 6)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for i, g := range res.Groups {
		out[g.Kind] = titles(g)
		if i == 0 {
			out["first"] = []string{g.Kind}
		}
	}
	return out
}

func TestSearch(t *testing.T) {
	s := seed(t)
	svc := &Service{Store: s}
	ctx := context.Background()

	r := find(t, svc, "le gu")
	if r["first"][0] != KindAuthor || len(r[KindBook]) != 2 {
		t.Errorf("le gu: %v", r)
	}
	r = find(t, svc, "earthsea")
	if r["first"][0] != KindSeries || r[KindBook][0] != "A Wizard of Earthsea" {
		t.Errorf("earthsea: %v", r)
	}
	r = find(t, svc, "978-0-547-77374-2")
	if len(r[KindBook]) != 1 || r[KindBook][0] != "A Wizard of Earthsea" {
		t.Errorf("isbn: %v", r)
	}
	r = find(t, svc, "bronte")
	if r[KindAuthor][0] != "Charlotte Brontë" || r[KindBook][0] != "Jane Eyre" {
		t.Errorf("accents: %v", r)
	}
	r = find(t, svc, "gothic")
	if len(r[KindBook]) != 1 {
		t.Errorf("tag: %v", r)
	}
	r = find(t, svc, "comfort")
	if r[KindShelf][0] != "Comfort reads" {
		t.Errorf("shelf: %v", r)
	}
	r = find(t, svc, "reading")
	if r[KindStatus][0] != "reading" {
		t.Errorf("status: %v", r)
	}
	r = find(t, svc, "kobo store")
	if r[KindSetting][0] != "kobo.proxyStore" {
		t.Errorf("setting: %v", r)
	}

	// The triggers keep the index current.
	if _, err := s.W.ExecContext(ctx, `UPDATE authors SET name = 'Ursula Le Guin' WHERE id = 1;
		UPDATE books SET title = 'The Farthest Shore' WHERE id = 2;
		UPDATE shelves SET name = 'Rainy days' WHERE id = 1;
		DELETE FROM books WHERE id = 3;`); err != nil {
		t.Fatal(err)
	}
	if r = find(t, svc, "farthest"); len(r[KindBook]) != 1 {
		t.Errorf("renamed book: %v", r)
	}
	if r = find(t, svc, "atuan"); len(r[KindBook]) != 0 {
		t.Errorf("old title still found: %v", r)
	}
	if r = find(t, svc, "rainy"); len(r[KindShelf]) != 1 {
		t.Errorf("renamed shelf: %v", r)
	}
	if r = find(t, svc, "jane"); len(r[KindBook]) != 0 {
		t.Errorf("deleted book still found: %v", r)
	}
	if r = find(t, svc, "bronte"); len(r[KindAuthor]) != 0 {
		t.Errorf("author without books found: %v", r)
	}
}
