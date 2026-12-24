package kobo

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/epub/epubtest"
	"bookserver/internal/store"
)

func TestImageIDs(t *testing.T) {
	b := &store.BookMeta{UUID: "0b9f6c1e-0000-4000-8000-000000000001"}
	if got := imageID(b); got != b.UUID {
		t.Errorf("no cover: %q", got)
	}
	b.CoverVersion = 12
	if got := imageID(b); got != b.UUID+"-12" {
		t.Errorf("version 12: %q", got)
	}
	// The third part is from before 2026-12-24; Kobos still have such ids.
	for id, attempt := range map[string]int64{b.UUID + "-12": 0, b.UUID + "-12-3": 3} {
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

// coverKobo keeps large covers the way a real Kobo does (files of a Libra 2,
// 2026-12-24): by id. It fetches one for a new book, and on a
// ChangedEntitlement for the id it has then; new details fetch nothing.
type coverKobo struct {
	*fakeKobo
	ids  map[string]string // book uuid -> image id it has
	kept map[string]bool   // image ids it keeps a cover for
}

// syncCovers syncs; fetch says whether cover requests get through. It returns
// what came, in order: "new <title>", "details <title>", "ask <title>".
func (k *coverKobo) syncCovers(fetch bool) []string {
	k.e.t.Helper()
	came := []string{}
	for _, en := range k.sync() {
		for kind, v := range en {
			md := get(v, "BookMetadata")
			if md == nil {
				continue
			}
			u, title := fmt.Sprint(get(md, "EntitlementId")), fmt.Sprint(get(md, "Title"))
			word := map[string]string{"NewEntitlement": "new ", "ChangedEntitlement": "ask ", "ChangedProductMetadata": "details "}[kind]
			came = append(came, word+title)
			if kind != "ChangedEntitlement" {
				k.ids[u] = fmt.Sprint(get(md, "CoverImageId"))
			}
			if id := k.ids[u]; kind != "ChangedProductMetadata" && fetch && !k.kept[id] && id != u {
				k.get(id, "1264/1680", http.StatusOK)
				k.kept[id] = true
			}
		}
	}
	return came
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

func (k *coverKobo) comes(label string, fetch bool, want ...string) {
	k.e.t.Helper()
	if got := k.syncCovers(fetch); !slices.Equal(got, want) {
		k.e.t.Errorf("%s: %q came, want %q", label, got, want)
	}
}

// offline checks the cover id of a book and whether the Kobo can show the
// cover without Wi-Fi.
func (k *coverKobo) offline(label string, b seeded, id string, kept bool) {
	k.e.t.Helper()
	if got := k.ids[b.UUID]; got != b.UUID+id || k.kept[got] != kept {
		k.e.t.Errorf("%s: id %q, kept %v; want %q, %v", label, got, k.kept[got], b.UUID+id, kept)
	}
}

func newCoverKobo(e *env, name string) *coverKobo {
	return &coverKobo{e.kobo(name), map[string]string{}, map[string]bool{}}
}

// A changed cover is on the Kobo after one sync, also without Wi-Fi later
// (owner, 2026-12-24): its id comes with the details, and the request to
// fetch it in the next round of the same sync. A changed title leaves the
// cover alone.
func TestChangedCoverIsKept(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha", Cover: true})
	k := newCoverKobo(e, "Libra")
	k.comes("first", true, "new Alpha")
	k.offline("first", a, "-1", true)

	e.exec("UPDATE books SET title = 'Beta' WHERE id = ?", a.ID)
	k.comes("title", true, "details Beta")
	k.offline("title", a, "-1", true)

	e.exec("UPDATE books SET cover_version = 2 WHERE id = ?", a.ID)
	k.comes("cover", true, "details Beta", "ask Beta", "details Beta")
	k.offline("cover", a, "-2", true)
	k.later(1000 * time.Hour)
	k.comes("nothing more", true)

	// Changed again, with a new file: it is asked for the cover it had, then
	// for the new one.
	e.exec("UPDATE books SET cover_version = 3 WHERE id = ?", a.ID)
	e.exec("UPDATE book_files SET sha256 = 'other' WHERE book_id = ? AND format = 'kepub'", a.ID)
	k.comes("cover and file", true, "ask Beta", "details Beta", "ask Beta", "details Beta")
	k.offline("cover and file", a, "-3", true)
	k.inStep("after the covers")
}

// The answer with a new cover's id gets lost: the same id comes again, and
// the request to fetch it follows with the next sync.
func TestChangedCoverLostAnswer(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha", Cover: true})
	k := newCoverKobo(e, "Libra")
	k.comes("first", true, "new Alpha")
	k.comes("confirmed", true)
	e.exec("UPDATE books SET cover_version = 2 WHERE id = ?", a.ID)
	expect(t, "lost", k.lose(), "changed Alpha")
	k.comes("again", true, "details Alpha")
	k.comes("asked", true, "ask Alpha", "details Alpha")
	k.offline("asked", a, "-2", true)
}

// A cover the Kobo could not fetch is asked for again under the same id,
// with growing waits, until it is there.
func TestMissedCoverIsAskedForAgain(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha", Cover: true})
	e.addBook(bookSpec{Title: "Bare"})
	k := newCoverKobo(e, "Libra")

	k.comes("first sync, Wi-Fi drops", false, "new Alpha", "new Bare")
	k.offline("first", a, "-1", false)
	k.comes("too soon", true)
	k.get(k.ids[a.UUID], "149/223", http.StatusOK) // small covers do not count
	k.later(4 * time.Minute)
	k.comes("still too soon", true)
	k.later(5 * time.Minute)
	k.comes("after the wait, dropped again", false, "ask Alpha", "details Alpha")
	k.get(a.UUID+"-1-1", "1264/1680", http.StatusOK) // not the id it has
	k.later(5 * time.Minute)
	k.comes("the second wait is longer", true)
	k.later(2 * time.Hour)
	k.comes("third time", true, "ask Alpha", "details Alpha")
	k.offline("third time", a, "-1", true)
	k.later(1000 * time.Hour)
	k.comes("fetched", true)
	k.inStep("after the covers")
}

// The server gives up after the last wait, and other Kobos are not affected.
func TestMissedCoverGivesUp(t *testing.T) {
	e := newEnv(t)
	e.addBook(bookSpec{Title: "Alpha", Cover: true})
	k, other := newCoverKobo(e, "Libra"), newCoverKobo(e, "Clara")
	k.comes("first", false, "new Alpha")
	other.comes("other Kobo", true, "new Alpha")
	for i := range coverWait[1:] {
		k.later(1000 * time.Hour)
		other.later(1000 * time.Hour)
		k.comes(fmt.Sprintf("request %d", i+1), false, "ask Alpha", "details Alpha")
		other.comes("other Kobo has it", true)
	}
	k.later(1000 * time.Hour)
	k.comes("given up", false)
}

// While the requests are tried on a real Kobo, a setting limits them to some
// books; the others keep waiting.
func TestCoverTrial(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha", Cover: true})
	b := e.addBook(bookSpec{Title: "Beta", Cover: true})
	k := newCoverKobo(e, "Libra")
	k.comes("first", true, "new Alpha", "new Beta")
	k.comes("confirmed", true)
	if err := e.svc.putSetting(e.ctx, keyCoverTrial, "x,"+a.UUID); err != nil {
		t.Fatal(err)
	}
	e.exec("UPDATE books SET cover_version = 2")
	k.comes("trial", true, "details Alpha", "details Beta", "ask Alpha", "details Alpha")
	k.offline("in the trial", a, "-2", true)
	k.offline("not in it", b, "-2", false)
	k.comes("nothing more", true)
	e.exec("UPDATE books SET cover_version = 3 WHERE id = ?", b.ID)
	k.comes("only a book not in it", true, "details Beta")
	k.comes("nothing more", true)
	e.exec("DELETE FROM settings WHERE key = ?", keyCoverTrial)
	k.comes("after the trial", true, "ask Beta", "details Beta")
	k.offline("after the trial", b, "-3", true)
}

// Books sent before covers were tracked have the bare uuid as the cover's id.
// They keep it, and the cover, until the picture changes.
func TestCoversFromBeforeTracking(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha", Cover: true})
	k := newCoverKobo(e, "Libra")
	k.comes("first", true, "new Alpha")
	k.sync() // confirms it
	k.ids[a.UUID] = a.UUID
	e.exec("DELETE FROM kobo_device_covers")
	k.comes("no row", true)
	k.get(a.UUID, "1264/1680", http.StatusOK)
	k.later(1000 * time.Hour)
	k.comes("taken as fetched", true)
	if _, body := e.do("GET", e.base(k.dev)+"/v1/library/"+a.UUID+"/metadata", ""); !strings.Contains(string(body), `"CoverImageId":"`+a.UUID+`"`) {
		t.Errorf("metadata: %s", body)
	}
	e.exec("UPDATE books SET title = 'Beta' WHERE id = ?", a.ID)
	k.comes("title", true, "details Beta")
	k.offline("title", a, "", false) // the id is the old one: its files stay
	e.exec("UPDATE books SET cover_version = 2 WHERE id = ?", a.ID)
	k.comes("cover", true, "details Beta", "ask Beta", "details Beta")
	k.offline("cover", a, "-2", true)

	// A fresh start or Reset forgets the covers.
	rows := func() int { return len(e.lines("SELECT book_uuid FROM kobo_device_covers")) }
	if _, err := e.svc.ResetDevice(e.ctx, k.dev.ID); err != nil || rows() != 0 {
		t.Fatalf("reset: %v, %d rows", err, rows())
	}
	k.wipe()
	k.ids, k.kept = map[string]string{}, map[string]bool{}
	k.comes("after the reset", false, "new Beta")
	e.exec("UPDATE kobo_device_covers SET attempt = 4")
	k.wipe()
	k.comes("a wiped Kobo starts over", true, "new Beta")
	k.offline("a wiped Kobo", a, "-2", true)
}

// A bare uuid fetched before the first sync with tracking counts as well.
func TestBareCoverFetched(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha", Cover: true})
	k := newCoverKobo(e, "Libra")
	k.comes("first", false, "new Alpha")
	e.exec("DELETE FROM kobo_device_covers")
	k.get(a.UUID, "1264/1680", http.StatusOK)
	if got := e.lines("SELECT image_id || ' ' || fetched FROM kobo_device_covers"); !slices.Equal(got, []string{a.UUID + " 1"}) {
		t.Errorf("rows %q", got)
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
	expect(t, "asked to fetch it", k.sync(), "changed Alpha", "newfile Alpha")
	(&coverKobo{fakeKobo: k}).get(a.UUID+"-2", "1264/1680", http.StatusOK)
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

	// Not known which file it has: it gets the present one.
	k.sync()
	e.exec("UPDATE kobo_device_books SET file_sha256 = NULL")
	e.exec("UPDATE books SET title = 'Epsilon' WHERE id = ?", a.ID)
	expect(t, "file not known", k.sync(), "changed Epsilon", "newfile Epsilon")
}

// A Kobo gets a large cover at the size it asks for: it does not keep one
// over 2 MiB, and the sync hangs on it (2026-12-24).
func TestHugeCoverIsMadeSmaller(t *testing.T) {
	e := newEnv(t)
	a := e.addBook(bookSpec{Title: "Alpha", Cover: true})
	k := newCoverKobo(e, "Libra")
	k.comes("first", false, "new Alpha")
	get := func(size string) image.Config {
		t.Helper()
		res, body := e.do("GET", e.base(k.dev)+"/"+a.UUID+"-1/"+size+"/80/False/image.jpg", "")
		cfg, format, err := image.DecodeConfig(bytes.NewReader(body))
		if err != nil || res.StatusCode != http.StatusOK || format != "jpeg" || res.Header.Get("Content-Type") != "image/jpeg" || len(body) > maxCoverBytes {
			t.Fatalf("%s: %d %s, %d bytes, %v", size, res.StatusCode, format, len(body), err)
		}
		return cfg
	}
	if c := get("1264/1680"); c.Width != 120 || c.Height != 180 {
		t.Errorf("small cover: %dx%d", c.Width, c.Height)
	}
	e.exec("UPDATE kobo_device_covers SET fetched = 0")

	// 3000 x 4475, with bytes after the picture up to 4 MB.
	huge := epubtest.JPEG(3000, 4475, color.RGBA{200, 20, 30, 255})
	huge = append(huge, make([]byte, 4_000_000)...)
	if err := os.WriteFile(e.paths.CoverPath(a.UUID, "full"), huge, 0o644); err != nil {
		t.Fatal(err)
	}
	if c := get("1264/1680"); c.Width != 1126 || c.Height != 1680 {
		t.Errorf("huge cover: %dx%d", c.Width, c.Height)
	}
	// It is noted after the picture went out, so the answer can be here first.
	fetched := func() bool {
		return slices.Equal(e.lines("SELECT fetched FROM kobo_device_covers"), []string{"1"})
	}
	for end := time.Now().Add(5 * time.Second); !fetched() && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if !fetched() {
		t.Error("the smaller cover does not count as fetched")
	}
}
