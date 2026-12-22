package kobo

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/store"
)

func TestImageIDs(t *testing.T) {
	b := &store.BookMeta{UUID: "0b9f6c1e-0000-4000-8000-000000000001"}
	if got := imageID(b, 0); got != b.UUID {
		t.Errorf("no cover: %q", got)
	}
	b.CoverVersion = 12
	for attempt, want := range map[int64]string{0: b.UUID + "-12", 3: b.UUID + "-12-3"} {
		id := imageID(b, attempt)
		if id != want {
			t.Errorf("attempt %d: %q, want %q", attempt, id, want)
		}
		if u, v, a := parseImageID(id); u != b.UUID || v != 12 || a != attempt {
			t.Errorf("parse %q: %q %d %d", id, u, v, a)
		}
	}
	// Anything else is not ours and stays whole.
	for _, id := range []string{b.UUID, "", "x", b.UUID + "-", b.UUID + "-0", b.UUID + "-x", b.UUID + "-1-", b.UUID + "-1-0", b.UUID + "-1-2-3", b.UUID + "12"} {
		if u, v, a := parseImageID(id); u != id || v != 0 || a != 0 {
			t.Errorf("parse %q: %q %d %d", id, u, v, a)
		}
	}
}

// coverKobo keeps large covers the way a real Kobo does: it asks once when a book arrives under a new cover id.
type coverKobo struct {
	*fakeKobo
	ids map[string]string // book uuid -> image id it has
}

// take syncs; fetch says whether cover requests get through. It returns the titles that arrived.
func (k *coverKobo) syncCovers(fetch bool) (arrived []string) {
	k.e.t.Helper()
	for _, en := range k.sync() {
		for kind, v := range en {
			md := get(v, "BookMetadata")
			if md == nil || kind == "ChangedEntitlement" { // a Kobo takes no details from that one
				continue
			}
			u, id := fmt.Sprint(get(md, "EntitlementId")), fmt.Sprint(get(md, "CoverImageId"))
			arrived = append(arrived, fmt.Sprint(get(md, "Title")))
			if k.ids[u] != id && fetch {
				k.get(id, "1264/1680", http.StatusOK)
			}
			k.ids[u] = id
		}
	}
	slices.Sort(arrived)
	return arrived
}

func (k *coverKobo) get(id, size string, want int) {
	k.e.t.Helper()
	if res, _ := k.e.do("GET", k.e.base(k.dev)+"/"+id+"/"+size+"/80/False/image.jpg", ""); res.StatusCode != want {
		k.e.t.Fatalf("cover %s at %s: %d, want %d", id, size, res.StatusCode, want)
	}
}

// later moves the offers back in time, as if d had passed.
func (k *coverKobo) later(d time.Duration) {
	k.e.t.Helper()
	k.e.exec("UPDATE kobo_device_covers SET offered_at = ? WHERE device_id = ?", time.Now().UTC().Add(-d), k.dev.ID)
}

func (k *coverKobo) arrives(label string, fetch bool, want ...string) {
	k.e.t.Helper()
	if got := k.syncCovers(fetch); !slices.Equal(got, want) {
		k.e.t.Errorf("%s: %q arrived, want %q", label, got, want)
	}
}

func newCoverKobo(e *env) *coverKobo { return &coverKobo{e.kobo("Libra"), map[string]string{}} }

// A large cover the Kobo missed is offered again under a new id, after a wait, until it is fetched (owner, 2026-12-19).
func TestMissedCoverIsOfferedAgain(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha", Cover: true})
	b := e.addBook(bookSpec{Title: "Bare"})
	k := newCoverKobo(e)

	k.arrives("first sync, Wi-Fi drops", false, "Alpha", "Bare")
	if k.ids[a.UUID] != a.UUID+"-1" || k.ids[b.UUID] != b.UUID {
		t.Fatalf("image ids: %v", k.ids)
	}
	k.arrives("too soon", true)
	k.get(k.ids[a.UUID], "149/223", http.StatusOK) // small covers do not count
	k.later(4 * time.Minute)
	k.arrives("still too soon", true)
	k.later(5 * time.Minute)
	k.arrives("after the wait, dropped again", false, "Alpha")
	if k.ids[a.UUID] != a.UUID+"-1-1" {
		t.Fatalf("second id: %q", k.ids[a.UUID])
	}
	k.get(a.UUID+"-1", "1264/1680", http.StatusOK) // under an id it no longer keeps
	k.later(coverRetry[0])
	k.arrives("the second wait is longer", true)
	k.later(coverRetry[1])
	k.arrives("third time", true, "Alpha")
	k.later(1000 * time.Hour)
	k.arrives("fetched", true)
	k.inStep("after the covers")

	// The details a Kobo asks for when downloading name the same cover.
	if _, body := e.do("GET", e.base(k.dev)+"/v1/library/"+a.UUID+"/metadata", ""); !strings.Contains(string(body), `"CoverImageId":"`+a.UUID+`-1-2"`) {
		t.Errorf("metadata: %s", body)
	}
}

// The server gives up after the last wait, and other Kobos are not affected.
func TestMissedCoverGivesUp(t *testing.T) {
	e := newEnv(t)
	e.addBook(bookSpec{Title: "Alpha", Cover: true})
	k, other := newCoverKobo(e), &coverKobo{e.kobo("Clara"), map[string]string{}}
	k.arrives("first", false, "Alpha")
	other.arrives("other Kobo", true, "Alpha")
	for i := range coverRetry {
		k.later(1000 * time.Hour)
		other.later(1000 * time.Hour)
		k.arrives(fmt.Sprintf("offer %d", i+1), false, "Alpha")
		other.arrives("other Kobo has it", true)
	}
	k.later(1000 * time.Hour)
	k.arrives("given up", false)
}

// A changed cover is new to the Kobo; a changed title keeps the cover's id.
func TestChangedCoverGetsNewID(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha", Cover: true})
	k := newCoverKobo(e)
	k.arrives("first", true, "Alpha")
	e.exec("UPDATE books SET title = 'Beta' WHERE id = ?", a.ID)
	k.arrives("title", true, "Beta")
	if k.ids[a.UUID] != a.UUID+"-1" {
		t.Errorf("id after a title change: %q", k.ids[a.UUID])
	}
	e.exec("UPDATE books SET cover_version = 2 WHERE id = ?", a.ID)
	k.arrives("cover changed, missed", false, "Beta")
	if k.ids[a.UUID] != a.UUID+"-2" {
		t.Errorf("id after a cover change: %q", k.ids[a.UUID])
	}
	k.get(a.UUID+"-1", "1264/1680", http.StatusOK) // the old id is no fetch of the new cover
	k.later(coverRetry[0])
	k.arrives("offered again", true, "Beta")
	k.later(1000 * time.Hour)
	k.arrives("fetched", true)
}

// Books sent before covers were tracked are left alone, and a bare uuid still gets the cover. A fresh start or Reset forgets the covers.
func TestCoversFromBeforeTracking(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha", Cover: true})
	k := newCoverKobo(e)
	k.arrives("first", false, "Alpha")
	k.sync() // confirms it
	e.exec("DELETE FROM kobo_device_covers")
	k.arrives("no row", true)
	k.get(a.UUID, "1264/1680", http.StatusOK)
	k.later(1000 * time.Hour)
	k.arrives("bare uuid fetched", true)

	rows := func() int { return len(e.lines("SELECT book_uuid FROM kobo_device_covers")) }
	if rows() != 1 {
		t.Fatalf("%d rows after the bare fetch", rows())
	}
	if _, err := e.svc.ResetDevice(e.ctx, k.dev.ID); err != nil || rows() != 0 {
		t.Fatalf("reset: %v, %d rows", err, rows())
	}
	k.wipe()
	k.ids = map[string]string{}
	k.arrives("after the reset", false, "Alpha")
	e.exec("UPDATE kobo_device_covers SET attempt = 4")
	k.wipe()
	k.ids = map[string]string{}
	k.arrives("a wiped Kobo starts over", true, "Alpha")
	if k.ids[a.UUID] != a.UUID+"-1" {
		t.Errorf("id after a fresh start: %q", k.ids[a.UUID])
	}
}

// A Kobo takes a known book's details, the cover's id among them, only from
// ChangedProductMetadata, and downloads a book again after ChangedEntitlement
// (Libra 2, 2026-12-22). So changed details must not come as a changed file.
func TestChangedDetailsAreNoNewFile(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha", Cover: true})
	k := e.kobo("Libra")
	expect(t, "first", k.sync(), "new Alpha")

	e.exec("UPDATE books SET cover_version = 2 WHERE id = ?", a.ID)
	entries := k.lose()
	expect(t, "new cover, lost", entries, "changed Alpha")
	entries = k.sync()
	expect(t, "new cover", entries, "changed Alpha")
	md := entry(entries, "ChangedProductMetadata", a.UUID)
	if got := get(md, "BookMetadata", "CoverImageId"); got != a.UUID+"-2" {
		t.Errorf("cover id %v", got)
	}
	if get(md, "BookMetadata", "EntitlementId") != a.UUID || get(md, "BookEntitlement", "IsRemoved") != false {
		t.Errorf("entry: %v", md)
	}
	expect(t, "nothing more", k.sync())

	e.exec("UPDATE books SET title = 'Beta' WHERE id = ?", a.ID)
	expect(t, "new title", k.sync(), "changed Beta")

	// A new file comes as one, with the details, also after a lost answer.
	e.exec("UPDATE book_files SET sha256 = 'other' WHERE book_id = ? AND format = 'kepub'", a.ID)
	expect(t, "new file, lost", k.lose(), "changed Beta", "newfile Beta")
	e.exec("UPDATE books SET title = 'Gamma' WHERE id = ?", a.ID)
	expect(t, "new file and title", k.sync(), "changed Gamma", "newfile Gamma")
	e.exec("UPDATE books SET title = 'Delta' WHERE id = ?", a.ID)
	expect(t, "title only again", k.sync(), "changed Delta")

	// A missed cover is offered again without a new download.
	e.exec("UPDATE kobo_device_covers SET offered_at = ?", time.Now().UTC().Add(-coverRetry[0]))
	expect(t, "missed cover", k.sync(), "changed Delta")

	// Not known which file it has: it gets the present one.
	k.sync()
	e.exec("UPDATE kobo_device_books SET file_sha256 = NULL")
	e.exec("UPDATE books SET title = 'Epsilon' WHERE id = ?", a.ID)
	expect(t, "file not known", k.sync(), "changed Epsilon", "newfile Epsilon")
}
