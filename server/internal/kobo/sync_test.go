package kobo

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"bookserver/internal/store"
)

func ptrTo[T any](v T) *T { return &v }

// First sync sends every ready book as new (metadata and reading state), a
// second sends nothing, a changed book is sent as changed and a book deleted
// from the library is removed from the Kobo; the file is the KEPUB, the EPUB
// only when conversion failed, and a book whose KEPUB is being made waits
// (architecture.md "KEPUB and Kobo sync", kobo.go rules).
func TestLibrarySyncLifecycle(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Kindred", Author: "Ann Writer", Series: "Standalones", SeriesIndex: 2})
	b := e.addBook(bookSpec{Title: "Broken Book", Kepub: "failed"})
	c := e.addBook(bookSpec{Title: "Slow Book", Kepub: "pending"})
	dev := e.device("Libra")
	base := e.base(dev)

	entries, tok, more := e.sync(dev, "")
	expect(t, "first sync", entries, "new Kindred", "new Broken Book")
	if more || !strings.HasPrefix(tok, "BS1.") {
		t.Fatalf("more=%v token=%q", more, tok)
	}
	for _, u := range []string{a.UUID, b.UUID} {
		ne := entry(entries, "NewEntitlement", u)
		if get(ne, "BookMetadata", "EntitlementId") != u || get(ne, "BookEntitlement", "IsRemoved") != false ||
			get(ne, "ReadingState", "EntitlementId") != u || get(ne, "ReadingState", "StatusInfo", "Status") != "ReadyToRead" {
			t.Fatalf("new entitlement %s: %v", u, ne)
		}
	}
	urls, _ := get(entry(entries, "NewEntitlement", a.UUID), "BookMetadata", "DownloadUrls").([]any)
	if len(urls) != 1 || get(urls[0], "Format") != "KEPUB" || get(urls[0], "Url") != base+"/download/"+a.UUID+"/kepub" ||
		get(urls[0], "Size") != float64(len(a.KEPUB)) {
		t.Fatalf("KEPUB download: %v", urls)
	}
	urls, _ = get(entry(entries, "NewEntitlement", b.UUID), "BookMetadata", "DownloadUrls").([]any)
	var formats []string
	for _, u := range urls {
		formats = append(formats, fmt.Sprint(get(u, "Format")))
		if get(u, "Url") != base+"/download/"+b.UUID+"/epub" || get(u, "Size") != float64(len(b.EPUB)) {
			t.Fatalf("EPUB download: %v", u)
		}
	}
	if !slices.Equal(formats, []string{"EPUB3", "EPUB"}) {
		t.Fatalf("EPUB formats: %v", formats)
	}

	entries, tok, _ = e.sync(dev, tok)
	expect(t, "second sync", entries)

	// The pending KEPUB is made: the book goes now.
	e.makeKepub(c)
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "KEPUB ready", entries, "new Slow Book")

	// Changed in the library: sent as changed, without reading state.
	e.exec("UPDATE books SET title = 'Kindred (Revised)', updated_at = ? WHERE id = ?", time.Now().UTC(), a.ID)
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "changed title", entries, "changed Kindred (Revised)")
	if ce := entry(entries, "ChangedProductMetadata", a.UUID); ce["ReadingState"] != nil {
		t.Fatalf("changed book carries reading state: %v", ce)
	}

	// The failed book gets its KEPUB after all: the Kobo gets the KEPUB.
	e.makeKepub(b)
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "failed book converted", entries, "changed Broken Book", "newfile Broken Book")
	urls, _ = get(entry(entries, "ChangedEntitlement", b.UUID), "BookMetadata", "DownloadUrls").([]any)
	if len(urls) != 1 || get(urls[0], "Format") != "KEPUB" {
		t.Fatalf("after conversion: %v", urls)
	}

	// Deleted from the library: removed from the Kobo, once.
	e.exec("DELETE FROM books WHERE id = ?", b.ID)
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "deleted book", entries, "removed "+b.UUID)
	entries, _, _ = e.sync(dev, tok)
	expect(t, "after removal", entries)

	if d := e.reload(dev); d.BookCount != 2 || d.LastSyncAt == nil {
		t.Fatalf("device after syncs: %+v", d)
	}
	e.mu.Lock()
	changed := e.changed
	e.mu.Unlock()
	if changed == 0 {
		t.Fatal("UIs were never told that the device changed")
	}
}

// One sync per device at a time: rounds that arrive together with the same
// token each bring every book, once, under a receipt of their own (the server
// cannot know which answer arrives), and leave nothing recorded twice
// (kobo.go Service.syncMu, receipts.go).
func TestConcurrentSyncsOfOneDevice(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	const books = 20
	for i := 0; i < books; i++ {
		e.addBook(bookSpec{Title: fmt.Sprintf("Book %02d", i)})
	}
	dev := e.device("Libra")
	results := make([][]map[string]any, 4)
	tokens := make([]string, len(results))
	errs := make([]error, len(results))
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := http.Get(e.base(dev) + "/v1/library/sync")
			if err != nil {
				errs[i] = err
				return
			}
			defer res.Body.Close()
			tokens[i] = res.Header.Get("X-Kobo-SyncToken")
			errs[i] = json.NewDecoder(res.Body).Decode(&results[i])
		}()
	}
	wg.Wait()
	last, receipts := 0, map[int64]bool{}
	for i, entries := range results {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		sent := map[string]int{}
		for _, en := range entries {
			if ne, ok := en["NewEntitlement"].(map[string]any); ok {
				sent[fmt.Sprint(get(ne, "BookEntitlement", "Id"))]++
			}
		}
		if len(sent) != books {
			t.Fatalf("%d of %d books sent", len(sent), books)
		}
		for u, n := range sent {
			if n != 1 {
				t.Errorf("%s sent %d times", u, n)
			}
		}
		r := parseToken(tokens[i]).Receipt
		if r == nil || receipts[*r] {
			t.Fatalf("receipt %v missing or given out twice", r)
		}
		receipts[*r] = true
		if *r > *parseToken(tokens[last]).Receipt {
			last = i
		}
	}
	if n := len(e.pending(dev)); n != books {
		t.Fatalf("%d books on the way, want %d", n, books)
	}
	entries, _, _ := e.sync(dev, tokens[last])
	expect(t, "afterwards", entries)
	if n := len(e.confirmed(dev)); n != books || len(e.pending(dev)) != 0 {
		t.Fatalf("%d books on the Kobo, %v on the way", n, e.pending(dev))
	}
}

// Each Kobo has its own sync state: what one was sent or removed does not
// change what another gets (kobo.go: "Each Kobo has its own token and sync state").
func TestDevicesHaveOwnSyncState(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	x := e.addBook(bookSpec{Title: "Shared"})
	d1, d2 := e.device("One"), e.device("Two")

	entries, tok1, _ := e.sync(d1, "")
	expect(t, "device 1 first", entries, "new Shared")
	entries, tok1, _ = e.sync(d1, tok1)
	expect(t, "device 1 second", entries)
	entries, tok2, _ := e.sync(d2, "")
	expect(t, "device 2 first", entries, "new Shared")

	if res, _ := e.do("DELETE", e.base(d1)+"/v1/library/"+x.UUID, ""); res.StatusCode != 204 {
		t.Fatalf("remove on device 1: %d", res.StatusCode)
	}
	e.exec("UPDATE books SET title = 'Shared (2nd ed.)', updated_at = ? WHERE id = ?", time.Now().UTC(), x.ID)
	entries, _, _ = e.sync(d1, tok1)
	expect(t, "device 1 after removing it", entries)
	entries, _, _ = e.sync(d2, tok2)
	expect(t, "device 2 still has it", entries, "changed Shared (2nd ed.)")
	if a, b := e.reload(d1).BookCount, e.reload(d2).BookCount; a != 0 || b != 1 {
		t.Fatalf("book counts %d %d", a, b)
	}
}

// A large library goes in rounds: the answer says "continue" until every
// book was sent, each book once, and a collection only names books the Kobo
// already has (kobosim.md: paged sync, "collections that name unknown books").
func TestSyncInRounds(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	const n = syncBatch + 5
	var books []seeded
	for i := 0; i < n; i++ {
		books = append(books, e.addBook(bookSpec{Title: fmt.Sprintf("Book %03d", i)}))
	}
	if _, err := e.st.CreateShelf(e.ctx, store.ShelfInput{Name: "Ends", BookIDs: []int64{books[0].ID, books[n-1].ID}}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	dev := e.device("Libra")

	seen := map[string]int{}
	tagSeen := false
	rounds, tok := 0, ""
	for more := true; more; rounds++ {
		if rounds == 5 {
			t.Fatal("sync never ends")
		}
		var entries []map[string]any
		entries, tok, more = e.sync(dev, tok)
		if more && len(entries) == 0 {
			t.Fatal("continue with an empty round")
		}
		for _, en := range entries {
			if ne, ok := en["NewEntitlement"].(map[string]any); ok {
				seen[fmt.Sprint(get(ne, "BookEntitlement", "Id"))]++
			}
		}
		for _, en := range entries {
			if nt, ok := en["NewTag"].(map[string]any); ok {
				tagSeen = true
				for _, u := range tagItems(nt) {
					if seen[u] == 0 {
						t.Errorf("collection names a book not sent yet: %s", u)
					}
				}
			}
		}
	}
	if rounds < 2 {
		t.Fatalf("%d books in %d round(s)", n, rounds)
	}
	if len(seen) != n || !tagSeen {
		t.Fatalf("%d of %d books sent, tag %v", len(seen), n, tagSeen)
	}
	for u, c := range seen {
		if c != 1 {
			t.Errorf("%s sent %d times", u, c)
		}
	}
	entries, _, more := e.sync(dev, tok)
	expect(t, "after the rounds", entries)
	if more {
		t.Fatal("continue after everything was sent")
	}
}

// Every shelf, manual and smart (with its current matches), goes to the
// Kobo as a collection; changes go once, a deleted shelf is deleted
// (architecture.md Shelves: "every shelf, smart ones included ... goes to every Kobo as a collection, one way").
func TestCollections(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha", Status: "read"})
	b := e.addBook(bookSpec{Title: "Beta", Status: "reading", Progress: 0.5})
	c := e.addBook(bookSpec{Title: "Gamma"})
	now := time.Now().UTC()
	fav, err := e.st.CreateShelf(e.ctx, store.ShelfInput{Name: "Favourites", BookIDs: []int64{c.ID, a.ID}}, now)
	if err != nil {
		t.Fatal(err)
	}
	done, err := e.st.CreateShelf(e.ctx, store.ShelfInput{Name: "Done", Filter: &store.ShelfFilter{Status: "read"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	dev := e.device("Libra")

	entries, tok, _ := e.sync(dev, "")
	expect(t, "first sync", entries, "new Alpha", "new Beta", "new Gamma", "newtag Favourites", "newtag Done")
	ft := entry(entries, "NewTag", "Favourites")
	if get(ft, "Tag", "Id") != tagID(fav) || get(ft, "Tag", "Type") != "UserTag" || !slices.Equal(tagItems(ft), []string{c.UUID, a.UUID}) {
		t.Fatalf("manual shelf collection: %v", ft)
	}
	if items, _ := get(ft, "Tag", "Items").([]any); len(items) == 0 || get(items[0], "Type") != "ProductRevisionTagItem" {
		t.Fatalf("collection items: %v", items)
	}
	dt := entry(entries, "NewTag", "Done")
	if get(dt, "Tag", "Id") != tagID(done) || !slices.Equal(tagItems(dt), []string{a.UUID}) {
		t.Fatalf("smart shelf collection: %v", dt)
	}

	entries, tok, _ = e.sync(dev, tok)
	expect(t, "nothing changed", entries)

	// A renamed shelf, and a book that now matches the smart shelf.
	name := "Best of all"
	if err := e.st.UpdateShelf(e.ctx, fav, store.ShelfPatch{Name: &name}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	e.setReading(b.ID, store.ReadingUpdate{Status: ptrTo("read")})
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "changed shelves", entries, "changedtag Best of all", "changedtag Done", "finished "+b.UUID)
	items := tagItems(entry(entries, "ChangedTag", "Done"))
	slices.Sort(items)
	want := []string{a.UUID, b.UUID}
	slices.Sort(want)
	if !slices.Equal(items, want) {
		t.Fatalf("smart shelf now %v, want %v", items, want)
	}
	if get(entry(entries, "ChangedTag", "Best of all"), "Tag", "Id") != tagID(fav) {
		t.Fatalf("renamed collection has another id: %v", entries)
	}

	// A deleted shelf is deleted on the Kobo, once.
	if err := e.st.DeleteShelf(e.ctx, fav); err != nil {
		t.Fatal(err)
	}
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "deleted shelf", entries, "deletedtag "+tagID(fav))
	entries, _, _ = e.sync(dev, tok)
	expect(t, "after deleting", entries)
}

// Collections sent before the item type was right are empty on the Kobo, though
// recorded as sent: each goes out once more, then not again.
func TestCollectionsOfOldFormatSentAgain(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha", Status: "read"})
	now := time.Now().UTC()
	fav, err := e.st.CreateShelf(e.ctx, store.ShelfInput{Name: "Favourites", BookIDs: []int64{a.ID}}, now)
	if err != nil {
		t.Fatal(err)
	}
	done, err := e.st.CreateShelf(e.ctx, store.ShelfInput{Name: "Done", Filter: &store.ShelfFilter{Status: "read"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	dev := e.device("Libra")
	_, tok, _ := e.sync(dev, "")
	entries, tok, _ := e.sync(dev, tok)
	expect(t, "in step", entries)

	// The versions as the server recorded them before: name and books only.
	for id, name := range map[int64]string{fav: "Favourites", done: "Done"} {
		data, _ := json.Marshal([]any{name, []string{a.UUID}})
		h := sha256.Sum256(data)
		res, err := e.st.W.Exec("UPDATE kobo_device_tags SET version = ? WHERE device_id = ? AND tag_id = ?",
			hex.EncodeToString(h[:12]), dev.ID, tagID(id))
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			t.Fatalf("collection %q was not recorded as sent", name)
		}
	}

	entries, tok, _ = e.sync(dev, tok)
	expect(t, "after the update", entries, "changedtag Favourites", "changedtag Done")
	for _, name := range []string{"Favourites", "Done"} {
		if items := tagItems(entry(entries, "ChangedTag", name)); !slices.Equal(items, []string{a.UUID}) {
			t.Errorf("collection %q sent again with %v", name, items)
		}
	}
	entries, _, _ = e.sync(dev, tok)
	expect(t, "once only", entries)
}

// A smart shelf on a Hardcover list follows that list on the Kobo: the books
// of it in the library, and changes after the next fetch.
func TestHardcoverListCollection(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a, b := e.addBook(bookSpec{Title: "Alpha"}), e.addBook(bookSpec{Title: "Beta"})
	now := time.Now().UTC()
	if _, err := e.st.W.Exec(`
		INSERT INTO hc_books (id, title, fetched_at) VALUES (501, 'a', ?1), (502, 'b', ?1), (503, 'not owned', ?1);
		UPDATE books SET hardcover_id = CASE id WHEN ?2 THEN 501 ELSE 502 END;
		INSERT INTO hc_lists (id, name, own, fetched_at) VALUES (10, 'Up Next', 1, ?1);
		INSERT INTO hc_list_books (list_id, hc_book_id, position) VALUES (10, 501, 1), (10, 503, 2);`, now, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateShelf(e.ctx, store.ShelfInput{Name: "Next", Filter: &store.ShelfFilter{HardcoverListID: 10}}, now); err != nil {
		t.Fatal(err)
	}
	dev := e.device("Libra")
	entries, tok, _ := e.sync(dev, "")
	expect(t, "first sync", entries, "new Alpha", "new Beta", "newtag Next")
	expectCollection(t, "first sync", entries, "NewTag", "Next", a)

	if _, err := e.st.W.Exec(`UPDATE hc_list_books SET hc_book_id = 502 WHERE hc_book_id = 501`); err != nil {
		t.Fatal(err)
	}
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "list changed", entries, "changedtag Next")
	expectCollection(t, "list changed", entries, "ChangedTag", "Next", b)
	entries, _, _ = e.sync(dev, tok)
	expect(t, "nothing changed", entries)
}

// A library search saved as a smart shelf is a collection of exactly the
// books the library finds for that text (pass 4, finding 6): by ISBN, and by
// several words from author and title. A changed ISBN changes the collection.
func TestSearchShelfCollection(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a, b := e.addBook(bookSpec{Title: "Alpha Station"}), e.addBook(bookSpec{Title: "Beta Station"})
	if _, err := e.st.W.Exec(`
		UPDATE books SET isbn = '9780547773742' WHERE id = ?1;
		INSERT INTO authors (id, name, sort_name) VALUES (900, 'Zoë Quill', 'Quill, Zoë');
		INSERT INTO book_authors (book_id, author_id, position) VALUES (?1, 900, 9), (?2, 900, 9);`, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	isbn, words := "978-0-547-77374-2", "zoe beta"
	for _, q := range []string{isbn, words} {
		if _, err := e.st.CreateShelf(e.ctx, store.ShelfInput{Name: q, Filter: &store.ShelfFilter{Q: q}}, now); err != nil {
			t.Fatal(err)
		}
	}
	library := func(q string, want int64) {
		t.Helper()
		items, _, err := e.st.ListBooks(e.ctx, store.BookListQuery{Q: q})
		if err != nil || len(items) != 1 || items[0].ID != want {
			t.Fatalf("library search %q: %v (%v), want book %d", q, items, err, want)
		}
	}
	library(isbn, a.ID)
	library(words, b.ID)
	dev := e.device("Libra")
	entries, tok, _ := e.sync(dev, "")
	expectCollection(t, "first sync", entries, "NewTag", isbn, a)
	expectCollection(t, "first sync", entries, "NewTag", words, b)

	if _, err := e.st.W.Exec(`UPDATE books SET isbn = CASE id WHEN ?1 THEN NULL ELSE '9780547773742' END`, a.ID); err != nil {
		t.Fatal(err)
	}
	library(isbn, b.ID)
	entries, _, _ = e.sync(dev, tok)
	expectCollection(t, "ISBN moved", entries, "ChangedTag", isbn, b)
}

// A collection names only books the Kobo has: a book whose KEPUB is still
// being made joins it, and the collection is sent again, in the sync that
// brings the book (BS-12). Manual and smart shelves alike.
func TestCollectionWaitsForKepub(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Ready", Status: "read"})
	p := e.addBook(bookSpec{Title: "Pending", Status: "read", Kepub: "pending"})
	e.shelf("Fav", p, a)
	if _, err := e.st.CreateShelf(e.ctx, store.ShelfInput{Name: "Done", Filter: &store.ShelfFilter{Status: "read"}}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	dev := e.device("Libra")

	entries, tok, _ := e.sync(dev, "")
	expect(t, "first sync", entries, "new Ready", "newtag Fav", "newtag Done")
	expectCollection(t, "first sync", entries, "NewTag", "Fav", a)
	expectCollection(t, "first sync", entries, "NewTag", "Done", a)
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "still converting", entries)

	e.makeKepub(p)
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "KEPUB ready", entries, "new Pending", "changedtag Fav", "changedtag Done")
	expectCollection(t, "KEPUB ready", entries, "ChangedTag", "Fav", p, a)
	if items := tagItems(entry(entries, "ChangedTag", "Done")); len(items) != 2 || !slices.Contains(items, p.UUID) || !slices.Contains(items, a.UUID) {
		t.Fatalf("smart shelf collection: %v", items)
	}
	entries, _, _ = e.sync(dev, tok)
	expect(t, "nothing changed", entries)
}

// A book removed on one Kobo leaves the collections there, stays out when the
// shelf changes, and stays in the collections of other Kobos (BS-12).
func TestCollectionDropsBookRemovedOnKobo(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Kept"})
	c := e.addBook(bookSpec{Title: "Removed later"})
	fav := e.shelf("Fav", a, c)
	libra, clara := e.device("Libra"), e.device("Clara")
	entries, libraTok, _ := e.sync(libra, "")
	expectCollection(t, "Libra, first sync", entries, "NewTag", "Fav", a, c)
	entries, claraTok, _ := e.sync(clara, "")
	expectCollection(t, "Clara, first sync", entries, "NewTag", "Fav", a, c)

	e.removeOnKobo(libra, c)
	entries, libraTok, _ = e.sync(libra, libraTok)
	expect(t, "after the removal", entries, "changedtag Fav")
	expectCollection(t, "after the removal", entries, "ChangedTag", "Fav", a)

	if err := e.st.UpdateShelf(e.ctx, fav, store.ShelfPatch{Name: ptrTo("Fav 2")}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	entries, _, _ = e.sync(libra, libraTok)
	expectCollection(t, "Libra, shelf renamed", entries, "ChangedTag", "Fav 2", a)
	entries, _, _ = e.sync(clara, claraTok)
	expectCollection(t, "Clara, shelf renamed", entries, "ChangedTag", "Fav 2", a, c)
}

// Collections are one way: what the Kobo does to the server's collections
// never changes a shelf; collections made on the Kobo belong to the store
// (kobo.go: "Shelves go to the Kobo as collections, one way").
func TestCollectionsOneWay(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha"})
	b := e.addBook(bookSpec{Title: "Beta"})
	fav, err := e.st.CreateShelf(e.ctx, store.ShelfInput{Name: "Favourites", BookIDs: []int64{a.ID}}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	dev := e.device("Libra")
	e.sync(dev, "")
	base, id := e.base(dev), tagID(fav)

	for _, r := range []struct{ method, path, body string }{
		{"PUT", "/v1/library/tags/" + id, `{"Name":"Renamed on the Kobo"}`},
		{"POST", "/v1/library/tags/" + id + "/items", `{"Items":[{"RevisionId":"` + b.UUID + `","Type":"ProductRevisionTagItem"}]}`},
		{"POST", "/v1/library/tags/" + id + "/items/delete", `{"Items":[{"RevisionId":"` + a.UUID + `","Type":"ProductRevisionTagItem"}]}`},
		{"DELETE", "/v1/library/tags/" + id, ""},
	} {
		if res, body := e.do(r.method, base+r.path, r.body); res.StatusCode != 200 {
			t.Errorf("%s %s: %d %s", r.method, r.path, res.StatusCode, body)
		}
	}
	sh, err := e.st.GetShelf(e.ctx, fav)
	if err != nil || sh.Name != "Favourites" {
		t.Fatalf("shelf changed by the Kobo: %+v %v", sh, err)
	}
	if ids, _ := e.st.ShelfBookIDs(e.ctx, fav); !slices.Equal(ids, []int64{a.ID}) {
		t.Fatalf("shelf books changed by the Kobo: %v", ids)
	}

	// A collection made on the Kobo (proxy off): accepted with an id, no shelf.
	res, body := e.do("POST", base+"/v1/library/tags", `{"Name":"Made on the Kobo","Items":[]}`)
	if res.StatusCode != 201 || !strings.HasPrefix(string(body), `"`) || len(strings.Trim(strings.TrimSpace(string(body)), `"`)) == 0 {
		t.Fatalf("new Kobo collection: %d %s", res.StatusCode, body)
	}
	if shelves, _ := e.st.ListShelves(e.ctx); len(shelves) != 1 {
		t.Fatalf("Kobo collection became a shelf: %+v", shelves)
	}
	if n := len(e.kstore.calls()); n != 0 {
		t.Fatalf("proxy off, yet the store was asked %d times", n)
	}

	// Proxy on: other collections go to the store, ours never do.
	e.settings(true, true)
	e.do("PUT", base+"/v1/library/tags/store-collection", `{"Name":"x"}`)
	e.do("DELETE", base+"/v1/library/tags/"+id, "")
	if e.kstore.count("PUT", "/v1/library/tags/store-collection") != 1 || e.kstore.count("DELETE", "/v1/library/tags/"+id) != 0 {
		t.Fatalf("store calls: %+v", e.kstore.calls())
	}
}

// Every Kobo gets every book and every shelf as a collection; there is no
// per-device choice (owner's rule, 2026-12-17; kobo.go rules).
func TestEveryKoboGetsEveryBook(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha"})
	b := e.addBook(bookSpec{Title: "Beta"})
	e.addBook(bookSpec{Title: "Gamma"})
	now := time.Now().UTC()
	e.st.CreateShelf(e.ctx, store.ShelfInput{Name: "One", BookIDs: []int64{a.ID}}, now)
	e.st.CreateShelf(e.ctx, store.ShelfInput{Name: "Two", BookIDs: []int64{b.ID}}, now)
	for _, name := range []string{"Libra", "Clara"} {
		entries, _, _ := e.sync(e.device(name), "")
		expect(t, name, entries, "new Alpha", "new Beta", "new Gamma", "newtag One", "newtag Two")
	}
}

// Removing a book on the Kobo never deletes it from the library and it is
// not sent again; a reset sends every book again (kobo.go rules, ResetDevice doc).
func TestRemovedOnKobo(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha", Author: "Ann Writer"})
	e.addBook(bookSpec{Title: "Beta"})
	dev := e.device("Libra")
	_, tok, _ := e.sync(dev, "")

	if res, body := e.do("DELETE", e.base(dev)+"/v1/library/"+a.UUID, ""); res.StatusCode != 204 {
		t.Fatalf("remove: %d %s", res.StatusCode, body)
	}
	if n := e.id("SELECT COUNT(*) FROM books WHERE id = ?", a.ID); n != 1 {
		t.Fatal("removing on the Kobo deleted the book from the library")
	}
	e.exec("UPDATE books SET title = 'Alpha Revised', updated_at = ? WHERE id = ?", time.Now().UTC(), a.ID)
	entries, tok, _ := e.sync(dev, tok)
	expect(t, "removed on the Kobo", entries)
	if d := e.reload(dev); d.BookCount != 1 {
		t.Fatalf("book count %d", d.BookCount)
	}
	sent, err := e.svc.RecentlySent(e.ctx, 10)
	if err != nil || len(sent) != 2 {
		t.Fatalf("recently sent: %+v %v", sent, err)
	}
	for _, s := range sent {
		if s.DeviceID != dev.ID || s.DeviceName != "Libra" || s.BookID == 0 || s.RemovedOnKobo != (s.BookID == a.ID) {
			t.Errorf("recently sent: %+v", s)
		}
		if s.BookID == a.ID && (s.Authors != "Ann Writer" || s.Title != "Alpha Revised") {
			t.Errorf("recently sent book: %+v", s)
		}
	}
	if sent, _ := e.svc.RecentlySent(e.ctx, 1); len(sent) != 1 {
		t.Fatalf("limit: %d", len(sent))
	}

	// Removing a book that is not the server's (a store book), proxy off.
	if res, body := e.do("DELETE", e.base(dev)+"/v1/library/"+uuid.NewString(), ""); res.StatusCode != 200 {
		t.Fatalf("remove store book: %d %s", res.StatusCode, body)
	}

	if _, err := e.svc.ResetDevice(e.ctx, dev.ID); err != nil {
		t.Fatal(err)
	}
	entries, _, _ = e.sync(dev, tok)
	expect(t, "after reset", entries, "new Alpha Revised", "new Beta")

	// A book deleted from the library shows in the activity without its id.
	e.exec("DELETE FROM books WHERE id = ?", a.ID)
	sent, _ = e.svc.RecentlySent(e.ctx, 10)
	gone := 0
	for _, s := range sent {
		if s.BookID == 0 {
			gone++
		}
	}
	if gone != 1 {
		t.Fatalf("deleted book in activity: %+v", sent)
	}
}

// The server sends reading state with a book's first send (a new Kobo
// starts where the last one was), afterwards only "Finished" for books read
// elsewhere, once, and never progress (architecture.md "Reading state rules").
func TestReadingStateToKobo(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	r := e.addBook(bookSpec{Title: "Reading One", Status: "reading", Progress: 0.25})
	f := e.addBook(bookSpec{Title: "Finished One", Status: "read"})
	w := e.addBook(bookSpec{Title: "Wanted One"})
	dev := e.device("Libra")

	entries, tok, _ := e.sync(dev, "")
	rs := func(u string) any { return get(entry(entries, "NewEntitlement", u), "ReadingState") }
	if get(rs(r.UUID), "StatusInfo", "Status") != "Reading" || get(rs(r.UUID), "CurrentBookmark", "ProgressPercent") != 25.0 {
		t.Fatalf("reading book: %v", rs(r.UUID))
	}
	if n, _ := get(rs(r.UUID), "StatusInfo", "TimesStartedReading").(float64); n < 1 {
		t.Fatalf("a book being read was never started: %v", rs(r.UUID))
	}
	if get(rs(f.UUID), "StatusInfo", "Status") != "Finished" || get(rs(f.UUID), "CurrentBookmark", "ProgressPercent") != 100.0 {
		t.Fatalf("finished book: %v", rs(f.UUID))
	}
	if get(rs(w.UUID), "StatusInfo", "Status") != "ReadyToRead" || get(rs(w.UUID), "CurrentBookmark", "ProgressPercent") != nil {
		t.Fatalf("unread book: %v", rs(w.UUID))
	}

	// Progress and other statuses changed in the library stay off the Kobo.
	e.setReading(r.ID, store.ReadingUpdate{Progress: ptrTo(0.6)})
	e.setReading(f.ID, store.ReadingUpdate{Status: ptrTo("want")})
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "progress in the library", entries)

	// A book read elsewhere: "Finished", once.
	e.setReading(w.ID, store.ReadingUpdate{Status: ptrTo("read")})
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "read elsewhere", entries, "finished "+w.UUID)
	if get(entry(entries, "ChangedReadingState", w.UUID), "ReadingState", "CurrentBookmark", "ProgressPercent") != 100.0 {
		t.Fatalf("finished state: %v", entries)
	}
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "finished sent twice", entries)

	// Finished on this Kobo itself: nothing to tell it.
	putState(t, e, dev, r.UUID, `{"ReadingStates":[{"EntitlementId":"`+r.UUID+`","LastModified":"2026-12-15T10:00:00Z",
		"StatusInfo":{"Status":"Finished","LastModified":"2026-12-15T10:00:00Z"}}]}`)
	if st, _ := e.libraryReading(r.ID); st != "read" {
		t.Fatalf("finished on the Kobo: library %q", st)
	}
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "finished on this Kobo", entries)

	// A second Kobo starts at the exact position the first one reported.
	p := e.addBook(bookSpec{Title: "Position One"})
	entries, tok, _ = e.sync(dev, tok)
	expect(t, "new book", entries, "new Position One")
	putState(t, e, dev, p.UUID, `{"ReadingStates":[{"EntitlementId":"`+p.UUID+`","LastModified":"2026-12-15T11:00:00Z",
		"StatusInfo":{"Status":"Reading","LastModified":"2026-12-15T11:00:00Z","TimesStartedReading":3},
		"Statistics":{"SpentReadingMinutes":30,"LastModified":"2026-12-15T11:00:00Z"},
		"CurrentBookmark":{"ProgressPercent":40,"LastModified":"2026-12-15T11:00:00Z","Location":{"Value":"kobo.7.1","Type":"KoboSpan","Source":"ch2.xhtml"}}}]}`)
	dev2 := e.device("Clara")
	entries, _, _ = e.sync(dev2, "")
	rs2 := get(entry(entries, "NewEntitlement", p.UUID), "ReadingState")
	if get(rs2, "StatusInfo", "Status") != "Reading" || get(rs2, "CurrentBookmark", "Location", "Value") != "kobo.7.1" ||
		get(rs2, "CurrentBookmark", "ProgressPercent") != 40.0 || get(rs2, "StatusInfo", "TimesStartedReading") != 3.0 {
		t.Fatalf("second Kobo's start: %v", rs2)
	}
}

// putState sends a Kobo's reading state for a book and checks it was taken.
func putState(t *testing.T, e *env, dev Device, bookUUID, body string) map[string]any {
	t.Helper()
	res, data := e.do("PUT", e.base(dev)+"/v1/library/"+bookUUID+"/state", body, "Content-Type", "application/json")
	if res.StatusCode != 200 {
		t.Fatalf("put state: %d %s", res.StatusCode, data)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil || out["RequestResult"] != "Success" {
		t.Fatalf("put state answer: %v %s", err, data)
	}
	return out
}

// Progress taken over from Hardcover once (owner, 2026-12-18): a Kobo's
// first sync of the book gets it as both percentages, and lower Kobo reports
// do not wind the library back until the Kobo passes it.
func TestSeededProgressToKobo(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	b := e.addBook(bookSpec{Title: "Seeded One", Status: "reading", Progress: 0.4})
	e.exec(`UPDATE reading_states SET progress_seed = 0.4, progress_seeded_at = ? WHERE book_id = ?`, time.Now().UTC(), b.ID)
	dev := e.device("Libra")

	entries, _, _ := e.sync(dev, "")
	bm := get(entry(entries, "NewEntitlement", b.UUID), "ReadingState", "CurrentBookmark")
	if get(bm, "ProgressPercent") != 40.0 || get(bm, "ContentSourceProgressPercent") != 40.0 {
		t.Fatalf("first sync bookmark: %v", bm)
	}

	seed := func() sql.NullFloat64 {
		var s sql.NullFloat64
		if err := e.st.R.QueryRow(`SELECT progress_seed FROM reading_states WHERE book_id = ?`, b.ID).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	report := func(at string, pct int) {
		putState(t, e, dev, b.UUID, fmt.Sprintf(`{"ReadingStates":[{"EntitlementId":"%s","LastModified":"%s",
			"StatusInfo":{"Status":"Reading","LastModified":"%s"},
			"CurrentBookmark":{"ProgressPercent":%d,"LastModified":"%s"}}]}`, b.UUID, at, at, pct, at))
	}
	// The Kobo opened it at the start: the library keeps 40 %.
	report("2026-12-18T10:00:00Z", 2)
	if _, p := e.libraryReading(b.ID); p.Float64 != 0.4 || !seed().Valid {
		t.Fatalf("after a lower report: progress %v seed %v", p, seed())
	}
	// Passing it: the Kobo's progress counts again and the guard ends.
	report("2026-12-18T11:00:00Z", 42)
	if _, p := e.libraryReading(b.ID); p.Float64 != 0.42 || seed().Valid {
		t.Fatalf("after passing: progress %v seed %v", p, seed())
	}
	report("2026-12-18T12:00:00Z", 10)
	if _, p := e.libraryReading(b.ID); p.Float64 != 0.1 {
		t.Fatalf("after the guard ended: progress %v, want 0.1", p)
	}
}

// While progress taken over from Hardcover guards a book, a lower Kobo report
// does not reach other Kobos either: they get the library's percentage and no
// exact position, at a first sync and when asking for the state. Once a Kobo
// passes the seed the guard is gone for good: its position is sent as reported,
// also when it later goes back on purpose.
func TestKoboSeedGuardOutgoingState(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	b := e.addBook(bookSpec{Title: "Seeded", Status: "reading", Progress: 0.6})
	e.exec(`UPDATE reading_states SET progress_seed = 0.6, progress_seeded_at = ? WHERE book_id = ?`, time.Now().UTC(), b.ID)
	dev := e.device("Libra")
	e.sync(dev, "")

	for i, step := range []struct {
		name     string
		report   int     // what the first Kobo reports, percent
		library  float64 // the library's progress afterwards
		want     float64 // percent sent to Kobos
		location bool    // the reported position is sent to Kobos
	}{
		{"behind the seed", 2, 0.6, 60, false},
		{"just past the seed", 62, 0.62, 62, true},
		{"back on purpose", 30, 0.3, 30, true},
	} {
		at := fmt.Sprintf("2026-12-18T1%d:00:00Z", i)
		pos := fmt.Sprintf("kobo.%d.1", step.report)
		putState(t, e, dev, b.UUID, fmt.Sprintf(`{"ReadingStates":[{"EntitlementId":"%s","LastModified":"%s",
			"StatusInfo":{"Status":"Reading","LastModified":"%s"},
			"CurrentBookmark":{"ProgressPercent":%d,"ContentSourceProgressPercent":%d,"LastModified":"%s",
			"Location":{"Value":"%s","Type":"KoboSpan","Source":"Text/c1.xhtml"}}}]}`, b.UUID, at, at, step.report, step.report, at, pos))
		if _, p := e.libraryReading(b.ID); p.Float64 != step.library {
			t.Fatalf("%s: library progress %v, want %v", step.name, p, step.library)
		}

		check := func(what string, state any) {
			t.Helper()
			bm := get(state, "CurrentBookmark")
			if get(state, "StatusInfo", "Status") != "Reading" || get(bm, "ProgressPercent") != step.want ||
				get(bm, "ContentSourceProgressPercent") != step.want {
				t.Errorf("%s, %s: %v, want %v %%", step.name, what, state, step.want)
			}
			if !step.location && get(bm, "Location") != nil {
				t.Errorf("%s, %s: sent the position %v", step.name, what, get(bm, "Location"))
			}
			if step.location && get(bm, "Location", "Value") != pos {
				t.Errorf("%s, %s: position %v, want %s", step.name, what, get(bm, "Location"), pos)
			}
		}
		fresh := e.device("New " + step.name)
		entries, _, _ := e.sync(fresh, "")
		check("a new Kobo's first sync", get(entry(entries, "NewEntitlement", b.UUID), "ReadingState"))
		for _, d := range []Device{dev, fresh} {
			res, data := e.do("GET", e.base(d)+"/v1/library/"+b.UUID+"/state", "")
			var states []any
			if err := json.Unmarshal(data, &states); err != nil || res.StatusCode != 200 || len(states) != 1 {
				t.Fatalf("%s, GET state for %s: %d %v %s", step.name, d.Name, res.StatusCode, err, data)
			}
			check("GET state for "+d.Name, states[0])
		}
	}
}

// A Kobo report that does not show it passed the progress taken over from
// Hardcover sends neither its position nor its time left to Kobos: also when
// it names a position without saying how far into the book that is. The time
// spent is real and stays. Once the Kobo passes the seed, all of it goes out.
func TestKoboSeedGuardPositionOnlyAndTimeLeft(t *testing.T) {
	for _, tc := range []struct {
		name, status, percent string // parts of the first report
	}{
		{"position only", `"StatusInfo":{"Status":"Reading","LastModified":"2026-12-18T10:00:00Z"},`, ""},
		{"position only, no status", "", ""},
		{"lower percentage", `"StatusInfo":{"Status":"Reading","LastModified":"2026-12-18T10:00:00Z"},`, `"ProgressPercent":2,`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.settings(false, true)
			b := e.addBook(bookSpec{Title: "Seeded", Status: "reading", Progress: 0.6})
			e.exec(`UPDATE reading_states SET progress_seed = 0.6, progress_seeded_at = ? WHERE book_id = ?`, time.Now().UTC(), b.ID)
			dev := e.device("Libra")
			e.sync(dev, "")

			// outgoing checks the state as a new Kobo's first sync and as an
			// answer to GET state.
			outgoing := func(when string, percent, spent float64, pos, left any) {
				t.Helper()
				check := func(what string, state any) {
					t.Helper()
					bm, stats := get(state, "CurrentBookmark"), get(state, "Statistics")
					if get(state, "StatusInfo", "Status") != "Reading" || get(bm, "ProgressPercent") != percent ||
						get(bm, "ContentSourceProgressPercent") != percent {
						t.Errorf("%s, %s: %v, want %v %%", when, what, state, percent)
					}
					if got := get(bm, "Location", "Value"); got != pos {
						t.Errorf("%s, %s: position %v, want %v", when, what, got, pos)
					}
					if got := get(stats, "RemainingTimeMinutes"); got != left {
						t.Errorf("%s, %s: time left %v, want %v", when, what, got, left)
					}
					if got := get(stats, "SpentReadingMinutes"); got != spent {
						t.Errorf("%s, %s: time spent %v, want %v", when, what, got, spent)
					}
				}
				fresh := e.device("New " + when)
				entries, _, _ := e.sync(fresh, "")
				check("a new Kobo's first sync", get(entry(entries, "NewEntitlement", b.UUID), "ReadingState"))
				res, data := e.do("GET", e.base(dev)+"/v1/library/"+b.UUID+"/state", "")
				var states []any
				if err := json.Unmarshal(data, &states); err != nil || res.StatusCode != 200 || len(states) != 1 {
					t.Fatalf("%s, GET state: %d %v %s", when, res.StatusCode, err, data)
				}
				check("GET state", states[0])
			}

			// 35 % is the place in the chapter, not in the book.
			putState(t, e, dev, b.UUID, fmt.Sprintf(`{"ReadingStates":[{"EntitlementId":"%s","LastModified":"2026-12-18T10:00:00Z",%s
				"Statistics":{"SpentReadingMinutes":5,"RemainingTimeMinutes":600,"LastModified":"2026-12-18T10:00:00Z"},
				"CurrentBookmark":{%s"ContentSourceProgressPercent":35,"LastModified":"2026-12-18T10:00:00Z",
				"Location":{"Value":"kobo.2.1","Type":"KoboSpan","Source":"Text/c1.xhtml"}}}]}`, b.UUID, tc.status, tc.percent))
			if _, p := e.libraryReading(b.ID); p.Float64 != 0.6 {
				t.Fatalf("library progress %v, want 0.6", p)
			}
			outgoing("behind the seed", 60, 5, nil, nil)

			putState(t, e, dev, b.UUID, fmt.Sprintf(`{"ReadingStates":[{"EntitlementId":"%s","LastModified":"2026-12-18T11:00:00Z",
				"StatusInfo":{"Status":"Reading","LastModified":"2026-12-18T11:00:00Z"},
				"Statistics":{"SpentReadingMinutes":50,"RemainingTimeMinutes":90,"LastModified":"2026-12-18T11:00:00Z"},
				"CurrentBookmark":{"ProgressPercent":62,"ContentSourceProgressPercent":62,"LastModified":"2026-12-18T11:00:00Z",
				"Location":{"Value":"kobo.62.1","Type":"KoboSpan","Source":"Text/c9.xhtml"}}}]}`, b.UUID))
			outgoing("past the seed", 62, 50, "kobo.62.1", 90.0)
		})
	}
}

// The place in the book, the place in the chapter and the time left belong to
// the percentage they came with: a report that only says the Kobo is at
// another percentage ends them, so no Kobo is sent the old place with the new
// percentage. The same percentage again keeps them.
func TestNewPercentageDropsTheOldPosition(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	b := e.addBook(bookSpec{Title: "Seeded", Status: "reading", Progress: 0.6})
	e.exec(`UPDATE reading_states SET progress_seed = 0.6, progress_seeded_at = ? WHERE book_id = ?`, time.Now().UTC(), b.ID)
	k := e.kobo("Libra")
	k.sync()
	report := func(at, stats, bookmark string) {
		t.Helper()
		putState(t, e, k.dev, b.UUID, fmt.Sprintf(`{"ReadingStates":[{"EntitlementId":"%s","LastModified":"%s",
			"StatusInfo":{"Status":"Reading","LastModified":"%s"},"Statistics":{%s},"CurrentBookmark":{%s}}]}`, b.UUID, at, at, stats, bookmark))
	}
	outgoing := func(label string, percent, content, pos, left any) {
		t.Helper()
		entries, _, _ := e.sync(e.device("New, "+label), "")
		st := get(entry(entries, "NewEntitlement", b.UUID), "ReadingState")
		bm := get(st, "CurrentBookmark")
		if get(bm, "ProgressPercent") != percent || get(bm, "ContentSourceProgressPercent") != content ||
			get(bm, "Location", "Value") != pos || get(st, "Statistics", "RemainingTimeMinutes") != left || get(st, "Statistics", "SpentReadingMinutes") != 5.0 {
			t.Errorf("%s: a new Kobo gets %v, want %v %%, chapter %v, position %v, %v minutes left", label, st, percent, content, pos, left)
		}
	}
	pos := func(v string) string {
		return `"Location":{"Value":"` + v + `","Type":"KoboSpan","Source":"Text/c1.xhtml"}`
	}

	report("2026-12-18T10:00:00Z", `"SpentReadingMinutes":5,"RemainingTimeMinutes":600`, `"ProgressPercent":2,"ContentSourceProgressPercent":35,`+pos("kobo.2.1"))
	report("2026-12-18T11:00:00Z", "", `"ProgressPercent":62`)
	outgoing("only a percentage", 62.0, nil, nil, nil)
	report("2026-12-18T12:00:00Z", `"RemainingTimeMinutes":90`, `"ProgressPercent":64,"ContentSourceProgressPercent":10,`+pos("kobo.64.1"))
	outgoing("everything new", 64.0, 10.0, "kobo.64.1", 90.0)
	report("2026-12-18T13:00:00Z", "", `"ProgressPercent":64`)
	outgoing("the same percentage", 64.0, 10.0, "kobo.64.1", 90.0)
}

// A Kobo's first word about a book may be a bookmark without a status. It then
// has the status it was sent with, on the way or confirmed: a book being read
// whose bookmark passes the progress taken over from Hardcover moves on in the
// library.
func TestFirstReportWithoutStatus(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		t.Run(fmt.Sprint("confirmed=", confirmed), func(t *testing.T) {
			e := newEnv(t)
			e.settings(false, true)
			b := e.addBook(bookSpec{Title: "Seeded", Status: "reading", Progress: 0.6})
			w := e.addBook(bookSpec{Title: "Wanted"})
			e.exec(`UPDATE reading_states SET progress_seed = 0.6, progress_seeded_at = ? WHERE book_id = ?`, time.Now().UTC(), b.ID)
			k := e.kobo("Libra")
			k.sync()
			if confirmed {
				k.sync()
			}
			k.report(b, "", "2026-12-18T10:00:00Z", 62)
			if st, p := e.libraryReading(b.ID); st != "reading" || p.Float64 != 0.62 {
				t.Errorf("library %q at %v, want reading at 0.62", st, p.Float64)
			}
			if n := e.id("SELECT COUNT(*) FROM reading_states WHERE progress_seed IS NOT NULL"); n != 0 {
				t.Error("the guard is still on")
			}
			if st, pct := e.koboState(b.ID); st != "Reading" || pct != 62 {
				t.Errorf("stored Kobo state %q %v, want Reading 62", st, pct)
			}
			// A book nobody started stays unread.
			k.report(w, "", "2026-12-18T10:00:00Z", 1)
			if st, _ := e.libraryReading(w.ID); st != "want" {
				t.Errorf("unread book: library %q, want want", st)
			}
		})
	}
}

// A Kobo that did not take the status a book was sent with, and first reports
// it as unread, does not make a book being read, or read, unread.
func TestFirstReportUnreadChangesNothing(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	r := e.addBook(bookSpec{Title: "Being read", Status: "reading", Progress: 0.4})
	f := e.addBook(bookSpec{Title: "Read", Status: "read"})
	k := e.kobo("Libra")
	k.sync()
	for _, b := range []seeded{r, f} {
		k.report(b, "ReadyToRead", "2026-12-18T10:00:00Z", 0)
	}
	if st, p := e.libraryReading(r.ID); st != "reading" || p.Float64 != 0.4 {
		t.Errorf("book being read: %q at %v", st, p.Float64)
	}
	if st, _ := e.libraryReading(f.ID); st != "read" {
		t.Errorf("read book: %q", st)
	}
}

func TestDeletedBookLeavesCollection(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha"})
	b := e.addBook(bookSpec{Title: "Beta"})
	_, err := e.st.CreateShelf(e.ctx, store.ShelfInput{Name: "Both", BookIDs: []int64{a.ID, b.ID}}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	dev := e.device("Libra")
	_, tok, _ := e.sync(dev, "")
	e.exec("DELETE FROM books WHERE id = ?", a.ID)
	changes, _, _ := e.sync(dev, tok)
	expect(t, "deleted", changes, "removed "+a.UUID, "changedtag Both")
	if !slices.Equal(tagItems(entry(changes, "ChangedTag", "Both")), []string{b.UUID}) {
		t.Fatal(changes)
	}
}
