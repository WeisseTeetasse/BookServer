package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func shelfOrder(t *testing.T, s *Store, id int64) []int64 {
	t.Helper()
	return listIDs(t, s, BookListQuery{ShelfID: id, Sort: "shelf"})
}

// Manual shelves: duplicates, zero and unknown books are ignored, adding a
// book already there changes nothing, "before" a book not on the shelf
// means the end, moving keeps the given order, moving a book in front of
// itself keeps it in place, and the changed books are reported.
func TestManualShelfOrderRules(t *testing.T) {
	s, ctx, now := shelfStore(t)
	id, err := s.CreateShelf(ctx, ShelfInput{Name: "M", BookIDs: []int64{2, 2, 1, 0, 99}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := shelfOrder(t, s, id); !slices.Equal(got, []int64{2, 1}) {
		t.Fatalf("created with %v", got)
	}
	step := func(name string, op ShelfBooksOp, ids []int64, before int64, wantChanged, wantOrder []int64) {
		t.Helper()
		changed, err := s.ChangeShelfBooks(ctx, id, op, ids, before, now)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(changed) != len(wantChanged) || (len(wantChanged) > 0 && !slices.Equal(changed, wantChanged)) {
			t.Errorf("%s: changed %v, want %v", name, changed, wantChanged)
		}
		if got := shelfOrder(t, s, id); !slices.Equal(got, wantOrder) {
			t.Fatalf("%s: order %v, want %v", name, got, wantOrder)
		}
	}
	step("add, one already there, one twice", ShelfAdd, []int64{1, 3, 3, 4}, 0, []int64{3, 4}, []int64{2, 1, 3, 4})
	step("add unknown book", ShelfAdd, []int64{99}, 0, nil, []int64{2, 1, 3, 4})
	step("add nothing", ShelfAdd, nil, 0, nil, []int64{2, 1, 3, 4})
	step("remove twice-listed and unknown", ShelfRemove, []int64{4, 99, 4}, 0, []int64{4}, []int64{2, 1, 3})
	step("add before a book not on the shelf goes last", ShelfAdd, []int64{4}, 77, []int64{4}, []int64{2, 1, 3, 4})
	step("add before the first", ShelfAdd, nil, 2, nil, []int64{2, 1, 3, 4})
	step("move one to the front", ShelfMove, []int64{4}, 2, nil, []int64{4, 2, 1, 3})
	step("move two, in the given order", ShelfMove, []int64{3, 2}, 4, nil, []int64{3, 2, 4, 1})
	step("move in front of itself keeps it", ShelfMove, []int64{2}, 2, nil, []int64{3, 2, 4, 1})
	step("move a block in front of one of its own", ShelfMove, []int64{4, 1}, 1, nil, []int64{3, 2, 4, 1})
	step("move to the end", ShelfMove, []int64{3}, 0, nil, []int64{2, 4, 1, 3})
	step("move unknown book", ShelfMove, []int64{99}, 2, nil, []int64{2, 4, 1, 3})
	step("remove nothing", ShelfRemove, nil, 0, nil, []int64{2, 4, 1, 3})

	// The shelf's own order reversed.
	if got := listIDs(t, s, BookListQuery{ShelfID: id, Sort: "shelf", Desc: true}); !slices.Equal(got, []int64{3, 1, 4, 2}) {
		t.Fatalf("reversed: %v", got)
	}
	// A book deleted from the library leaves the shelf.
	if _, err := s.W.ExecContext(ctx, `DELETE FROM books WHERE id = 4`); err != nil {
		t.Fatal(err)
	}
	if got := shelfOrder(t, s, id); !slices.Equal(got, []int64{2, 1, 3}) {
		t.Fatalf("after deleting book 4: %v", got)
	}
	for _, op := range []ShelfBooksOp{ShelfAdd, ShelfRemove, ShelfMove} {
		if _, err := s.ChangeShelfBooks(ctx, 999, op, []int64{1}, 0, now); !errors.Is(err, ErrShelfNotFound) {
			t.Errorf("op %d on a missing shelf: %v", op, err)
		}
	}
}

// Requests the store refuses come back as InvalidError and change nothing.
func TestShelfValidation(t *testing.T) {
	s, ctx, now := shelfStore(t)
	desc := true
	for _, tc := range []struct {
		name string
		in   ShelfInput
	}{
		{"empty name", ShelfInput{Name: ""}},
		{"blank name", ShelfInput{Name: "   "}},
		{"unknown kind", ShelfInput{Name: "K", Kind: "folder"}},
		{"manual with a filter", ShelfInput{Name: "K", Kind: "manual", Filter: &ShelfFilter{}}},
		{"smart with books", ShelfInput{Name: "K", Kind: "smart", BookIDs: []int64{1}}},
		{"unknown sort", ShelfInput{Name: "K", Sort: "random"}},
		{"own order on a smart shelf", ShelfInput{Name: "K", Filter: &ShelfFilter{}, Sort: "shelf", Desc: &desc}},
		{"unknown status", ShelfInput{Name: "K", Filter: &ShelfFilter{Status: "unread"}}},
		{"rating above 5", ShelfInput{Name: "K", Filter: &ShelfFilter{MinRating: 5.5}}},
		{"negative rating", ShelfInput{Name: "K", Filter: &ShelfFilter{MinRating: -1}}},
		{"negative days", ShelfInput{Name: "K", Filter: &ShelfFilter{AddedWithinDays: -1}}},
	} {
		if _, err := s.CreateShelf(ctx, tc.in, now); !errors.As(err, new(InvalidError)) {
			t.Errorf("%s: err %v, want InvalidError", tc.name, err)
		}
	}
	if all, _ := s.ListShelves(ctx); len(all) != 0 {
		t.Fatalf("refused requests created shelves: %+v", all)
	}

	a, err := s.CreateShelf(ctx, ShelfInput{Name: "  Space  "}, now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateShelf(ctx, ShelfInput{Name: "Other", Description: "about", Filter: &ShelfFilter{Status: "read"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if sh, _ := s.GetShelf(ctx, a); sh.Name != "Space" || sh.Kind != "manual" {
		t.Fatalf("trimmed name / inferred kind: %+v", sh)
	}
	if sh, _ := s.GetShelf(ctx, b); sh.Kind != "smart" || sh.Filter == nil || sh.Filter.Status != "read" || sh.Description != "about" {
		t.Fatalf("smart shelf from a filter: %+v", sh)
	}
	if _, err := s.CreateShelf(ctx, ShelfInput{Name: " space "}, now); !errors.As(err, new(InvalidError)) {
		t.Fatalf("same name with other case and spaces: %v", err)
	}

	str := func(v string) *string { return &v }
	later := now.Add(time.Minute)
	for _, tc := range []struct {
		name string
		id   int64
		p    ShelfPatch
	}{
		{"rename to another shelf's name", a, ShelfPatch{Name: str("OTHER")}},
		{"blank name", a, ShelfPatch{Name: str(" ")}},
		{"filter on a manual shelf", a, ShelfPatch{Filter: &ShelfFilter{}}},
		{"own order on a smart shelf", b, ShelfPatch{Sort: str("shelf")}},
		{"unknown sort", a, ShelfPatch{Sort: str("random")}},
		{"bad filter", b, ShelfPatch{Filter: &ShelfFilter{Status: "finished"}}},
	} {
		if err := s.UpdateShelf(ctx, tc.id, tc.p, later); !errors.As(err, new(InvalidError)) {
			t.Errorf("%s: err %v, want InvalidError", tc.name, err)
		}
	}
	if sh, _ := s.GetShelf(ctx, a); sh.Name != "Space" || !sh.UpdatedAt.Equal(now) {
		t.Fatalf("refused patches changed the shelf: %+v", sh)
	}
	if err := s.UpdateShelf(ctx, a, ShelfPatch{Name: str("SPACE")}, later); err != nil {
		t.Fatalf("renaming to its own name in other case: %v", err)
	}
	if err := s.UpdateShelf(ctx, b, ShelfPatch{Description: str("")}, later); err != nil {
		t.Fatal(err)
	}
	if sh, _ := s.GetShelf(ctx, b); sh.Description != "" || !sh.UpdatedAt.Equal(later) {
		t.Fatalf("an empty description removes it: %+v", sh)
	}
	if err := s.UpdateShelf(ctx, 999, ShelfPatch{Name: str("x")}, later); !errors.Is(err, ErrShelfNotFound) {
		t.Fatalf("update missing: %v", err)
	}
	if err := s.DeleteShelf(ctx, 999); !errors.Is(err, ErrShelfNotFound) {
		t.Fatalf("delete missing: %v", err)
	}
	if _, err := s.GetShelf(ctx, 999); !errors.Is(err, ErrShelfNotFound) {
		t.Fatalf("get missing: %v", err)
	}
}

// Each shelf keeps the sort it is shown in: manual shelves default to their
// own order, smart ones to newest first; covers follow that sort (at most 6).
func TestShelfSortAndCovers(t *testing.T) {
	s, ctx, now := shelfStore(t)
	for i := 5; i <= 9; i++ {
		at := now.Add(time.Duration(i) * time.Minute)
		if _, err := s.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, cover_version, added_at, updated_at)
			VALUES (?, ?, ?, ?, 1, ?, ?)`, i, fmt.Sprint("u", i), fmt.Sprint("Book ", i), fmt.Sprint("Book ", i), at, at); err != nil {
			t.Fatal(err)
		}
	}
	m, _ := s.CreateShelf(ctx, ShelfInput{Name: "M", BookIDs: []int64{9, 1, 8, 2, 7, 3, 6, 4}}, now)
	sm, _ := s.CreateShelf(ctx, ShelfInput{Name: "S", Kind: "smart"}, now)
	f := false
	titled, _ := s.CreateShelf(ctx, ShelfInput{Name: "T", Filter: &ShelfFilter{}, Sort: "title", Desc: &f}, now)

	sh, _ := s.GetShelf(ctx, m)
	if sh.Sort != "shelf" || sh.Desc || sh.BookCount != 8 || len(sh.Covers) != 6 {
		t.Fatalf("manual defaults: %+v", sh)
	}
	if got := coverIDs(sh.Covers); !slices.Equal(got, []int64{9, 1, 8, 2, 7, 3}) {
		t.Fatalf("manual covers %v", got)
	}
	sh, _ = s.GetShelf(ctx, sm)
	if sh.Sort != "added" || !sh.Desc || sh.BookCount != 9 || sh.Filter == nil {
		t.Fatalf("smart defaults (empty filter matches all): %+v", sh)
	}
	if got := coverIDs(sh.Covers); !slices.Equal(got, []int64{9, 8, 7, 6, 5, 4}) {
		t.Fatalf("smart covers %v", got)
	}
	sh, _ = s.GetShelf(ctx, titled)
	if sh.Sort != "title" || sh.Desc {
		t.Fatalf("chosen sort: %+v", sh)
	}
	if got := coverIDs(sh.Covers); !slices.Equal(got, []int64{5, 6, 7, 8, 9, 2}) {
		t.Fatalf("title covers %v", got)
	}
	empty := ""
	if err := s.UpdateShelf(ctx, titled, ShelfPatch{Sort: &empty}, now); err != nil {
		t.Fatal(err)
	}
	if sh, _ = s.GetShelf(ctx, titled); sh.Sort != "added" {
		t.Fatalf("an empty sort goes back to the default: %+v", sh)
	}
	all, err := s.ListShelves(ctx)
	if err != nil || len(all) != 3 || all[0].ID != m || all[0].BookCount != 8 || all[2].ID != titled {
		t.Fatalf("list: %+v %v", all, err)
	}
}

func coverIDs(cs []CoverItem) []int64 {
	out := []int64{}
	for _, c := range cs {
		out = append(out, c.BookID)
	}
	return out
}

// A smart shelf that refers to a deleted shelf, or to shelves that refer
// back to it in a longer loop, matches nothing; its filter's "added within"
// counts from the list's Now.
func TestSmartShelfReferences(t *testing.T) {
	s, ctx, now := shelfStore(t)
	x, _ := s.CreateShelf(ctx, ShelfInput{Name: "X", BookIDs: []int64{3, 4}}, now)
	onX, _ := s.CreateShelf(ctx, ShelfInput{Name: "On X", Filter: &ShelfFilter{ShelfID: x}}, now)
	if got := listIDs(t, s, BookListQuery{ShelfID: onX, Sort: "title"}); !slices.Equal(got, []int64{3, 4}) {
		t.Fatalf("on X: %v", got)
	}
	if err := s.DeleteShelf(ctx, x); err != nil {
		t.Fatal(err)
	}
	if got := listIDs(t, s, BookListQuery{ShelfID: onX}); len(got) != 0 {
		t.Fatalf("referring to a deleted shelf: %v", got)
	}
	if sh, err := s.GetShelf(ctx, onX); err != nil || sh.BookCount != 0 {
		t.Fatalf("shelf on a deleted shelf: %+v %v", sh, err)
	}

	a, _ := s.CreateShelf(ctx, ShelfInput{Name: "A", Filter: &ShelfFilter{}}, now)
	b, _ := s.CreateShelf(ctx, ShelfInput{Name: "B", Filter: &ShelfFilter{ShelfID: a}}, now)
	c, _ := s.CreateShelf(ctx, ShelfInput{Name: "C", Filter: &ShelfFilter{ShelfID: b}}, now)
	if err := s.UpdateShelf(ctx, a, ShelfPatch{Filter: &ShelfFilter{ShelfID: c}}, now); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{a, b, c} {
		if got := listIDs(t, s, BookListQuery{ShelfID: id}); len(got) != 0 {
			t.Errorf("shelf %d in a loop matches %v", id, got)
		}
		if _, n, err := s.LibraryCounts(ctx, BookListQuery{ShelfID: id}); err != nil || n != 0 {
			t.Errorf("counts of shelf %d in a loop: %d %v", id, n, err)
		}
	}
	if _, err := s.ListShelves(ctx); err != nil {
		t.Fatal(err)
	}
	if refs, err := s.BookShelves(ctx, 1); err != nil || len(refs) != 0 {
		t.Fatalf("book 1 shelves: %v %v", refs, err)
	}

	recent, _ := s.CreateShelf(ctx, ShelfInput{Name: "Recent", Filter: &ShelfFilter{AddedWithinDays: 30}}, now)
	if got := listIDs(t, s, BookListQuery{ShelfID: recent, Now: now, Sort: "title"}); !slices.Equal(got, []int64{3, 4}) {
		t.Fatalf("recent now: %v", got)
	}
	if got := listIDs(t, s, BookListQuery{ShelfID: recent, Now: now.AddDate(0, 0, 45)}); len(got) != 0 {
		t.Fatalf("recent 45 days later: %v", got)
	}
	wild, _ := s.CreateShelf(ctx, ShelfInput{Name: "Wild", Filter: &ShelfFilter{Q: "%"}}, now)
	if got := listIDs(t, s, BookListQuery{ShelfID: wild}); len(got) != 0 {
		t.Fatalf("a %% in a smart shelf's text is literal: %v", got)
	}
}

// The four reading statuses as built-in shelves: in the order want,
// reading, read, dnf, with counts (no row = want) and up to 6 covers,
// newest first.
func TestStatusShelvesCovers(t *testing.T) {
	s := seedFilters(t)
	ctx := context.Background()
	for i := 10; i <= 14; i++ {
		at := filterNow.Add(-time.Duration(i) * time.Minute)
		if _, err := s.W.ExecContext(ctx, `INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at)
			VALUES (?, ?, 'x', 'x', ?, ?)`, i, fmt.Sprint("u", i), at, at); err != nil {
			t.Fatal(err)
		}
	}
	st, err := s.StatusShelves(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, sh := range st {
		order = append(order, sh.Status)
	}
	if !slices.Equal(order, []string{"want", "reading", "read", "dnf"}) {
		t.Fatalf("order %v", order)
	}
	if st[0].BookCount != 8 || st[1].BookCount != 1 || st[2].BookCount != 2 || st[3].BookCount != 1 {
		t.Fatalf("counts %+v", st)
	}
	if got := coverIDs(st[0].Covers); !slices.Equal(got, []int64{10, 11, 12, 13, 14, 6}) {
		t.Fatalf("want covers %v", got)
	}
	if got := coverIDs(st[2].Covers); !slices.Equal(got, []int64{7, 1}) {
		t.Fatalf("read covers %v", got)
	}
}

// OrderShelves ignores unknown and repeated ids; the shelves left out keep
// their order after the listed ones.
func TestOrderShelvesIgnoresUnknown(t *testing.T) {
	s, ctx, now := shelfStore(t)
	a, _ := s.CreateShelf(ctx, ShelfInput{Name: "A"}, now)
	b, _ := s.CreateShelf(ctx, ShelfInput{Name: "B"}, now)
	c, _ := s.CreateShelf(ctx, ShelfInput{Name: "C"}, now)
	d, _ := s.CreateShelf(ctx, ShelfInput{Name: "D"}, now)
	if err := s.OrderShelves(ctx, []int64{99, d, d, b}); err != nil {
		t.Fatal(err)
	}
	all, _ := s.ListShelves(ctx)
	var got []int64
	for _, sh := range all {
		got = append(got, sh.ID)
	}
	if !slices.Equal(got, []int64{d, b, a, c}) {
		t.Fatalf("order %v, want %v", got, []int64{d, b, a, c})
	}
	e, _ := s.CreateShelf(ctx, ShelfInput{Name: "E"}, now)
	all, _ = s.ListShelves(ctx)
	if all[len(all)-1].ID != e {
		t.Fatalf("a new shelf goes last: %+v", all)
	}
}

// Book ids of shelves: a manual shelf in its order, a smart one newest
// first, a missing one empty; several shelves give each book once, by id.
func TestShelfBookIDs(t *testing.T) {
	s, ctx, now := shelfStore(t)
	m, _ := s.CreateShelf(ctx, ShelfInput{Name: "M", BookIDs: []int64{4, 1}}, now)
	sm, _ := s.CreateShelf(ctx, ShelfInput{Name: "Read", Filter: &ShelfFilter{Status: "read"}}, now)
	if ids, err := s.ShelfBookIDs(ctx, m); err != nil || !slices.Equal(ids, []int64{4, 1}) {
		t.Fatalf("manual %v %v", ids, err)
	}
	if ids, err := s.ShelfBookIDs(ctx, sm); err != nil || !slices.Equal(ids, []int64{3, 1}) {
		t.Fatalf("smart %v %v", ids, err)
	}
	if ids, err := s.ShelfBookIDs(ctx, 999); err != nil || len(ids) != 0 || ids == nil {
		t.Fatalf("missing %#v %v", ids, err)
	}
	if ids, err := s.BookIDsOnShelves(ctx, []int64{m, sm, 999}); err != nil || !slices.Equal(ids, []int64{1, 3, 4}) {
		t.Fatalf("union %v %v", ids, err)
	}
	if ids, err := s.BookIDs(ctx); err != nil || !slices.Equal(ids, []int64{1, 2, 3, 4}) {
		t.Fatalf("all books %v %v", ids, err)
	}
	got, err := s.GetShelvesByID(ctx, []int64{sm, 999, m})
	if err != nil || len(got) != 2 || got[0].ID != sm || got[1].ID != m || got[1].BookCount != 2 {
		t.Fatalf("by id: %+v %v", got, err)
	}
}
