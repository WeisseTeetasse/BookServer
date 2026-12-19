package kobo

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"bookserver/internal/store"
)

// capture returns what is logged from now on.
func capture(t *testing.T) *bytes.Buffer {
	t.Helper()
	old := slog.Default()
	buf := &bytes.Buffer{}
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return buf
}

// What an answer holds is on the way until the Kobo comes back with its
// token; only then does it count as on the Kobo. A lost answer leaves nothing
// behind, and no retry leaves a row twice.
func TestAnswerCountsOnceConfirmed(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha", Status: "reading", Progress: 0.2})
	b := e.addBook(bookSpec{Title: "Beta"})
	fav := tagID(e.shelf("Fav", a))
	k := e.kobo("Libra")

	first := []string{"put Alpha Reading", "put Beta ReadyToRead", "put tag " + fav}
	for range 3 {
		k.lose()
		e.expectRows("lost: on the way", e.pending(k.dev), first...)
		e.expectRows("lost: on the Kobo", e.confirmed(k.dev))
	}
	k.round()
	e.expectRows("arrived: on the Kobo", e.confirmed(k.dev))
	expect(t, "confirming", k.sync())
	onKobo := []string{"Alpha Reading", "Beta ReadyToRead", "tag " + fav}
	e.expectRows("confirmed: on the Kobo", e.confirmed(k.dev), onKobo...)
	e.expectRows("confirmed: on the way", e.pending(k.dev))

	// One of everything.
	e.exec("UPDATE books SET title = 'Alpha 2', updated_at = ? WHERE id = ?", time.Now().UTC(), a.ID)
	e.setReading(a.ID, store.ReadingUpdate{Status: ptrTo("read")})
	e.exec("DELETE FROM books WHERE id = ?", b.ID)
	next := tagID(e.shelf("Next"))
	if err := e.st.DeleteShelf(e.ctx, 1); err != nil {
		t.Fatal(err)
	}
	onKobo = []string{"Alpha 2 Reading", b.UUID + " ReadyToRead", "tag " + fav}
	for range 2 {
		k.lose()
		e.expectRows("changes lost: on the way", e.pending(k.dev),
			"put Alpha 2 Reading", "status Alpha 2 Finished", "delete "+b.UUID, "put tag "+next, "delete tag "+fav)
		e.expectRows("changes lost: on the Kobo", e.confirmed(k.dev), onKobo...)
	}
	k.round()
	expect(t, "confirming the changes", k.sync())
	e.expectRows("changes confirmed: on the Kobo", e.confirmed(k.dev), "Alpha 2 Finished", "tag "+next)
	e.expectRows("changes confirmed: on the way", e.pending(k.dev))
}

// The Kobo's token confirms what it stands for even when the server cannot
// work out the next answer.
func TestConfirmationSurvivesAFailedAnswer(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	e.addBook(bookSpec{Title: "Alpha"})
	k := e.kobo("Libra")
	k.round()
	e.addBook(bookSpec{Title: "Beta"})
	e.exec("CREATE TRIGGER broken BEFORE INSERT ON kobo_sync_pending BEGIN SELECT RAISE(ABORT, 'broken'); END")
	k.syncFails()
	e.expectRows("on the Kobo", e.confirmed(k.dev), "Alpha ReadyToRead")
	e.expectRows("on the way", e.pending(k.dev))
	e.exec("DROP TRIGGER broken")
	expect(t, "afterwards", k.sync(), "new Beta")
	k.inStep("afterwards")
}

// What one Kobo loses, retries or starts over never touches another's rows.
func TestReceiptsArePerKobo(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha"})
	e.shelf("Fav", a)
	libra, clara := e.kobo("Libra"), e.kobo("Clara")
	clara.sync()
	e.addBook(bookSpec{Title: "Beta"})
	clara.lose() // Clara has Alpha and Fav, and Beta on the way
	before := e.rowsOf(clara.dev)
	e.expectRows("Clara has", e.confirmed(clara.dev), "Alpha ReadyToRead", "tag "+tagID(1))
	e.expectRows("on the way to Clara", e.pending(clara.dev), "put Beta ReadyToRead")

	libra.lose()
	libra.sync()
	libra.sync()
	libra.wipe()
	libra.sync()
	e.removeOnKobo(libra.dev, a)
	libra.sync()
	if _, err := e.svc.ResetDevice(e.ctx, libra.dev.ID); err != nil {
		t.Fatal(err)
	}
	if after := e.rowsOf(clara.dev); after != before {
		t.Fatalf("Clara's rows changed:\n%s\nbefore:\n%s", after, before)
	}
	expect(t, "Clara goes on", clara.sync(), "new Beta")
}

// Which books and collections a token brings: one the server cannot place
// starts over with everything but what was removed on that Kobo; one from
// before receipts takes over what was recorded then.
func TestTokensTheServerDidNotExpect(t *testing.T) {
	all := []string{"new Alpha", "new Beta", "newtag Fav"}
	for _, tc := range []struct {
		name  string
		token func(k *fakeKobo, first string) string // first: the token of the first answer
		setup string                                 // SQL on kobo_devices
		want  []string
		log   string
	}{
		{"no token", func(*fakeKobo, string) string { return "" }, "", all, "KOB-111"},
		{"a store token", func(*fakeKobo, string) string { return "eyJ0eXAi.OiJKV1Qi" }, "", all, "KOB-111"},
		{"a broken token", func(*fakeKobo, string) string { return tokenPrefix + "!!!" }, "", all, "KOB-111"},
		{"receipt 0", func(*fakeKobo, string) string { return syncToken{Receipt: ptrTo(int64(0))}.String() }, "", all, "KOB-111"},
		{"an older receipt", func(_ *fakeKobo, first string) string { return first }, "", all, "KOB-233"},
		{"a receipt never given out", func(*fakeKobo, string) string { return syncToken{Receipt: ptrTo(int64(99))}.String() }, "", all, "KOB-233"},
		{"before receipts, after newer ones", func(*fakeKobo, string) string { return syncToken{Store: "s"}.String() }, "", all, "KOB-233"},
		{"before receipts", func(*fakeKobo, string) string { return syncToken{Store: "s"}.String() },
			"UPDATE kobo_devices SET sync_issued = 0, sync_confirmed = NULL", nil, ""},
		{"the last receipt", func(k *fakeKobo, _ string) string { return k.tok }, "", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.settings(false, true)
			a := e.addBook(bookSpec{Title: "Alpha"})
			b := e.addBook(bookSpec{Title: "Beta"})
			r := e.addBook(bookSpec{Title: "Removed"})
			e.shelf("Fav", b, a, r)
			k := e.kobo("Libra")
			k.round()
			first := k.tok
			e.removeOnKobo(k.dev, r)
			k.sync()
			k.sync()
			if tc.setup != "" {
				e.exec(tc.setup)
			}
			token := tc.token(k, first)
			buf := capture(t)

			// Lost a few times, then taken.
			for i := range 3 {
				entries, _, _ := e.sync(k.dev, token)
				expect(t, fmt.Sprint("try ", i+1), entries, tc.want...)
			}
			entries, next, _ := e.sync(k.dev, token)
			expect(t, "taken", entries, tc.want...)
			if len(tc.want) > 0 {
				expectCollection(t, "taken", entries, "NewTag", "Fav", b, a)
			}
			for _, code := range []string{"KOB-111", "KOB-233"} {
				if got := strings.Contains(buf.String(), "code="+code); got != (code == tc.log) {
					t.Errorf("%s logged: %v\n%s", code, got, buf)
				}
			}
			entries, _, _ = e.sync(k.dev, next)
			expect(t, "afterwards", entries)
			e.expectRows("on the Kobo", e.confirmed(k.dev), "Alpha ReadyToRead", "Beta ReadyToRead", "Removed ReadyToRead, removed", "tag "+tagID(1))
			e.expectRows("on the way", e.pending(k.dev))
		})
	}
}

// After a database restore the Kobo's receipt can be ahead. New receipts then
// go above it, so that it never confirms an answer the Kobo did not get.
func TestReceiptsGoAboveARestoredDatabase(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	e.addBook(bookSpec{Title: "Alpha"})
	k := e.kobo("Libra")
	k.tok = syncToken{Receipt: ptrTo(int64(3))}.String()
	for i := range 5 {
		expect(t, fmt.Sprint("lost ", i+1), k.lose(), "new Alpha")
	}
	k.sync()
	if r := parseToken(k.tok).Receipt; r == nil || *r <= 3 {
		t.Fatalf("receipt %v, want one above 3", r)
	}
	k.inStep("afterwards")
}

// A Kobo from before receipts whose first new answer gets lost: what it had
// is still known, and the new book is sent again.
func TestTokenFromBeforeReceiptsLosesNothing(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha"})
	k := e.kobo("Libra")
	k.sync()
	k.sync()
	e.exec("UPDATE kobo_devices SET sync_issued = 0, sync_confirmed = NULL")
	k.tok = syncToken{}.String()
	if j := tokenJSON(k.tok); len(j) != 0 {
		t.Fatalf("not a token from before receipts: %v", j)
	}
	e.addBook(bookSpec{Title: "Beta"})
	e.exec("UPDATE books SET title = 'Alpha 2', updated_at = ? WHERE id = ?", time.Now().UTC(), a.ID)
	for range 2 {
		expect(t, "lost", k.lose(), "new Beta", "changed Alpha 2")
	}
	expect(t, "taken", k.sync(), "new Beta", "changed Alpha 2")
	expect(t, "afterwards", k.sync())
	k.inStep("afterwards")
}

// Two syncs overlap with the same token (the Kobo gave up waiting and asked
// again). Whichever answer it keeps, it ends up with everything.
func TestOverlappingSyncsLoseNothing(t *testing.T) {
	for keep, name := range []string{"first answer kept", "second answer kept"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.settings(false, true)
			a := e.addBook(bookSpec{Title: "Alpha"})
			e.addBook(bookSpec{Title: "Beta"})
			k := e.kobo("Libra")
			k.sync()
			k.sync()
			e.exec("DELETE FROM books WHERE id = ?", a.ID)
			e.addBook(bookSpec{Title: "Gamma"})

			want := []string{"removed " + a.UUID, "new Gamma"}
			var tokens [2]string
			var answers [2][]map[string]any
			for i := range 2 {
				answers[i], tokens[i], _ = e.sync(k.dev, k.tok)
				expect(t, fmt.Sprint("answer ", i+1), answers[i], want...)
				e.addBook(bookSpec{Title: fmt.Sprint("Later ", i+1)}) // in no answer before it
				want = append(want, fmt.Sprint("new Later ", i+1))
			}
			k.take(answers[keep])
			k.tok = tokens[keep]
			k.sync()
			k.inStep("afterwards")
			expect(t, "afterwards", k.sync())
			for _, b := range e.confirmed(k.dev) {
				if !slices.Contains([]string{"Beta ReadyToRead", "Gamma ReadyToRead", "Later 1 ReadyToRead", "Later 2 ReadyToRead"}, b) {
					t.Errorf("on the Kobo: %q", b)
				}
			}
		})
	}
}

// A book removed on the Kobo before the Kobo confirmed it stays off it, like
// any other, and leaves its collections.
func TestRemovedOnKoboWhileOnTheWay(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha"})
	r := e.addBook(bookSpec{Title: "Removed", Status: "reading", Progress: 0.5})
	e.shelf("Fav", a, r)
	k := e.kobo("Libra")
	k.round()
	e.removeOnKobo(k.dev, r)
	e.expectRows("right away", e.confirmed(k.dev), "Removed Reading, removed")

	for range 2 {
		entries := k.lose()
		expect(t, "confirming (lost)", entries, "changedtag Fav")
		expectCollection(t, "confirming (lost)", entries, "ChangedTag", "Fav", a)
	}
	expect(t, "confirming", k.sync(), "changedtag Fav")
	expect(t, "afterwards", k.sync())
	e.expectRows("afterwards", e.confirmed(k.dev), "Alpha ReadyToRead", "Removed Reading, removed", "tag "+tagID(1))
	if d := e.reload(k.dev); d.BookCount != 1 {
		t.Fatalf("book count %d", d.BookCount)
	}

	// Deleted from the library too: nothing to tell the Kobo, nothing kept.
	e.exec("DELETE FROM books WHERE id = ?", r.ID)
	expect(t, "deleted", k.lose())
	e.expectRows("deleted", e.confirmed(k.dev), "Alpha ReadyToRead", "tag "+tagID(1))
}

// What the Kobo reports about a book while the book, or a Finished, is still
// on the way to it wins.
func TestStatusReportedWhileOnTheWay(t *testing.T) {
	const at = "2026-12-18T10:00:00Z"
	t.Run("new book", func(t *testing.T) {
		e := newEnv(t)
		e.settings(false, true)
		b := e.addBook(bookSpec{Title: "Alpha"})
		k := e.kobo("Libra")
		k.round()
		k.report(b, "Finished", at, 100)
		if st, _ := e.libraryReading(b.ID); st != "read" {
			t.Fatalf("library %q, want read", st)
		}
		e.expectRows("on the way", e.pending(k.dev), "put Alpha Finished")
		expect(t, "its Finished does not come back", k.sync())
		e.expectRows("on the Kobo", e.confirmed(k.dev), "Alpha Finished")
	})
	t.Run("changed book", func(t *testing.T) {
		e := newEnv(t)
		e.settings(false, true)
		b := e.addBook(bookSpec{Title: "Alpha"})
		k := e.kobo("Libra")
		k.sync()
		k.sync()
		e.exec("UPDATE books SET title = 'Alpha 2', updated_at = ? WHERE id = ?", time.Now().UTC(), b.ID)
		k.round()
		k.report(b, "Reading", at, 10)
		expect(t, "afterwards", k.sync())
		e.expectRows("on the Kobo", e.confirmed(k.dev), "Alpha 2 Reading")
	})
	t.Run("Finished on the way", func(t *testing.T) {
		e := newEnv(t)
		e.settings(false, true)
		b := e.addBook(bookSpec{Title: "Alpha"})
		k := e.kobo("Libra")
		k.sync()
		k.report(b, "Reading", "2026-12-17T10:00:00Z", 40)
		e.setReading(b.ID, store.ReadingUpdate{Status: ptrTo("read")})
		expect(t, "read elsewhere", k.lose(), "finished "+b.UUID)
		e.expectRows("on the way", e.pending(k.dev), "status Alpha Finished")
		k.report(b, "Reading", at, 45) // it never heard of it
		e.expectRows("after the report", e.pending(k.dev))
		e.expectRows("after the report", e.confirmed(k.dev), "Alpha Reading")
		expect(t, "sent again", k.sync(), "finished "+b.UUID)
		expect(t, "afterwards", k.sync())
		e.expectRows("afterwards", e.confirmed(k.dev), "Alpha Finished")
	})
}

// A reset right after an answer, before the Kobo confirmed it: everything is
// sent again, books removed on the Kobo too.
func TestResetForgetsWhatIsOnTheWay(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha"})
	k := e.kobo("Libra")
	k.sync()
	k.sync()
	e.removeOnKobo(k.dev, a)
	b := e.addBook(bookSpec{Title: "Beta"})
	e.shelf("Fav", a, b)
	expect(t, "before the reset", k.sync(), "new Beta", "newtag Fav")
	if _, err := e.svc.ResetDevice(e.ctx, k.dev.ID); err != nil {
		t.Fatal(err)
	}
	e.expectRows("reset: on the way", e.pending(k.dev))
	e.expectRows("reset: on the Kobo", e.confirmed(k.dev))
	for range 2 {
		expect(t, "after the reset (lost)", k.lose(), "new Alpha", "new Beta", "newtag Fav")
	}
	expect(t, "after the reset", k.sync(), "new Alpha", "new Beta", "newtag Fav")
	expect(t, "afterwards", k.sync())
}

// Settings > Kobo: books on the way count and show as waiting until the
// Kobo's next sync confirms them.
func TestActivityShowsBooksOnTheWay(t *testing.T) {
	e := newEnv(t)
	e.settings(false, true)
	a := e.addBook(bookSpec{Title: "Alpha"})
	b := e.addBook(bookSpec{Title: "Beta"})
	k := e.kobo("Libra")
	check := func(label string, count int, want ...string) {
		t.Helper()
		sent, err := e.svc.RecentlySent(e.ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, s := range sent {
			got = append(got, fmt.Sprintf("%s waiting=%v removed=%v", s.Title, s.Waiting, s.RemovedOnKobo))
			if s.SyncedAt.IsZero() || time.Since(s.SyncedAt) > time.Minute {
				t.Errorf("%s: %s sent at %v", label, s.Title, s.SyncedAt)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: recently sent\n got  %q\n want %q", label, got, want)
		}
		if d := e.reload(k.dev); d.BookCount != count {
			t.Errorf("%s: book count %d, want %d", label, d.BookCount, count)
		}
	}
	check("before", 0)
	k.round()
	check("sent", 2, "Alpha waiting=true removed=false", "Beta waiting=true removed=false")
	e.removeOnKobo(k.dev, b)
	check("one removed before it was confirmed", 1, "Alpha waiting=true removed=false", "Beta waiting=false removed=true")
	k.sync()
	check("confirmed", 1, "Alpha waiting=false removed=false", "Beta waiting=false removed=true")

	e.exec("UPDATE books SET title = 'Alpha 2', updated_at = ? WHERE id = ?", time.Now().UTC(), a.ID)
	k.round()
	check("a change sent", 1, "Alpha 2 waiting=true removed=false", "Beta waiting=false removed=true")
	k.sync()
	e.exec("DELETE FROM books WHERE id = ?", a.ID)
	k.round()
	check("its removal sent", 0, "Beta waiting=false removed=true")
}

// A Kobo that synced with the Kobo store before brings the store's own token:
// the store gets it, and the Kobo gets every book. A refused sign-in never
// puts a store token in place of the server's.
func TestStoreTokenIsPassedOn(t *testing.T) {
	e := newEnv(t)
	e.addBook(bookSpec{Title: "Alpha"})
	k := e.kobo("Libra")
	k.tok = "eyJ0eXAi.OiJKV1Qi"
	e.kstore.setHandler(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Kobo-SyncToken", "eyJ0eXAi.next")
		if r.Header.Get("Authorization") == "Bearer expired" {
			http.Error(w, "expired", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`[]`))
	})
	expect(t, "first sync", k.sync(), "new Alpha")
	if got := e.kstore.last().Header.Get("X-Kobo-SyncToken"); got != "eyJ0eXAi.OiJKV1Qi" {
		t.Fatalf("the store got %q", got)
	}
	if j := tokenJSON(k.tok); j["store"] != "eyJ0eXAi.next" || j["r"] != 1.0 {
		t.Fatalf("token for the Kobo: %v", j)
	}
	res, _ := e.do("GET", e.base(k.dev)+"/v1/library/sync", "", "Authorization", "Bearer expired", "X-Kobo-SyncToken", k.tok)
	if res.StatusCode != http.StatusUnauthorized || res.Header.Get("X-Kobo-SyncToken") != "" {
		t.Fatalf("expired sign-in: %d, token %q", res.StatusCode, res.Header.Get("X-Kobo-SyncToken"))
	}
	expect(t, "signed in again", k.sync())
	if got := e.kstore.last().Header.Get("X-Kobo-SyncToken"); got != "eyJ0eXAi.next" {
		t.Fatalf("the store got %q", got)
	}
}
