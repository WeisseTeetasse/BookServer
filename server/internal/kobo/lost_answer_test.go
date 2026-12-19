package kobo

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"bookserver/internal/store"
)

// A sync answer that never reaches the Kobo (BS-06): the Kobo asks again with
// the token it had, and gets what the lost answer held. These tests look only
// at what a Kobo sees.

// The very first answer gets lost: the Kobo has no token yet.
func TestLostFirstAnswerIsSentAgain(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	for _, n := range []string{"One", "Two", "Three"} {
		e.addBook(bookSpec{Title: n})
	}
	k := e.kobo("Libra")
	expect(t, "first answer (lost)", k.lose(), "new One", "new Two", "new Three")
	expect(t, "second answer (lost)", k.lose(), "new One", "new Two", "new Three")
	expect(t, "third answer", k.sync(), "new One", "new Two", "new Three")
	expect(t, "afterwards", k.sync())
	k.inStep("afterwards")
}

// An answer with one of everything gets lost: the retry with the previous
// token brings the same again, and after that there is nothing left.
func TestLostAnswerIsSentAgain(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	changed := e.addBook(bookSpec{Title: "Changed"})
	gone := e.addBook(bookSpec{Title: "Gone"})
	read := e.addBook(bookSpec{Title: "Read"})
	e.addBook(bookSpec{Title: "Same"})
	renamed, dropped := e.shelf("Shelf", changed, read), e.shelf("Dropped", read)
	k := e.kobo("Libra")
	k.sync()
	expect(t, "nothing yet", k.sync())
	k.inStep("before the changes")

	e.exec("UPDATE books SET title = 'Changed 2', updated_at = ? WHERE id = ?", time.Now().UTC(), changed.ID)
	e.exec("DELETE FROM books WHERE id = ?", gone.ID)
	e.setReading(read.ID, store.ReadingUpdate{Status: ptrTo("read")})
	added := e.addBook(bookSpec{Title: "Added"})
	if err := e.st.UpdateShelf(e.ctx, renamed, store.ShelfPatch{Name: ptrTo("Shelf 2")}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	e.shelf("Fresh", added, read) // first: a new shelf takes over the id of a deleted last one
	if err := e.st.DeleteShelf(e.ctx, dropped); err != nil {
		t.Fatal(err)
	}

	want := []string{"changed Changed 2", "removed " + gone.UUID, "finished " + read.UUID, "new Added",
		"changedtag Shelf 2", "deletedtag " + tagID(dropped), "newtag Fresh"}
	expect(t, "lost answer", k.lose(), want...)
	expect(t, "lost again", k.lose(), want...)
	entries := k.sync()
	expect(t, "retry", entries, want...)
	expectCollection(t, "retry", entries, "NewTag", "Fresh", added, read)
	expect(t, "with the new token", k.sync())
	k.inStep("after the retry")
}

// A long sync loses a round in the middle and the last one. The Kobo goes on
// where it was: every book arrives once, whatever kind of change it is.
func TestLostRoundsAreSentAgain(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	const n = 250
	var books []seeded
	for i := range n {
		books = append(books, e.addBook(bookSpec{Title: fmt.Sprintf("Book %03d", i)}))
	}
	kept := e.shelf("Kept", books[0], books[n-1])
	dropped := e.shelf("Dropped", books[1])
	k := e.kobo("Libra")

	// round loses a round first when told to, and checks that the retry is the same.
	round := func(label string, lost bool, size int, more bool) {
		t.Helper()
		var before []string
		if lost {
			before = what(k.lose())
		}
		entries, m := k.round()
		if len(entries) != size || m != more {
			t.Fatalf("%s: %d entries, more %v, want %d, %v", label, len(entries), m, size, more)
		}
		if lost && !slices.Equal(what(entries), before) {
			t.Fatalf("%s: the retry is another round:\n%s", label, diff(what(entries), before))
		}
	}
	once := func(label string) {
		t.Helper()
		for _, b := range books {
			if c := k.got[b.UUID]; c != 1 && k.name[b.UUID] != "" {
				t.Errorf("%s: %s arrived %d times", label, b.Title, c)
			}
		}
		k.got = map[string]int{}
	}

	round("round 1", false, 100, true)
	round("round 2", true, 100, true)
	round("round 3", true, 50+2, false)
	k.inStep("first sync")
	once("first sync")
	round("quiet", true, 0, false)

	// 120 books change; one is deleted, one is read, the shelves change.
	now := time.Now().UTC()
	for _, b := range books[:120] {
		e.exec("UPDATE books SET title = title || ' (2nd)', updated_at = ? WHERE id = ?", now, b.ID)
	}
	e.exec("DELETE FROM books WHERE id = ?", books[200].ID)
	e.setReading(books[0].ID, store.ReadingUpdate{Status: ptrTo("read")})
	if err := e.st.UpdateShelf(e.ctx, kept, store.ShelfPatch{Name: ptrTo("Kept 2")}, now); err != nil {
		t.Fatal(err)
	}
	e.shelf("Added", books[5])
	if err := e.st.DeleteShelf(e.ctx, dropped); err != nil {
		t.Fatal(err)
	}
	late := e.addBook(bookSpec{Title: "Late"})

	round("changes, round 1", true, 100, true)
	// The other 21 changes, the new book, Finished and three collections.
	round("changes, round 2", true, 21+1+1+3, false)
	if k.name[late.UUID] != "Late" || k.name[books[200].UUID] != "" {
		t.Fatalf("new book %q, deleted book %q", k.name[late.UUID], k.name[books[200].UUID])
	}
	k.inStep("after the changes")
	for _, b := range books[:120] {
		if k.got[b.UUID] != 1 {
			t.Errorf("%s changed once and arrived %d times", b.Title, k.got[b.UUID])
		}
	}
	round("quiet again", false, 0, false)
}
