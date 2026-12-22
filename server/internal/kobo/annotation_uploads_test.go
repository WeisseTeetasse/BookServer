package kobo

// A list of highlights from Kobo's cloud and an upload that overtakes it
// (pass-6 review, point 12): the new highlight must not go to the trash, the
// deleted one must not come back.

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"bookserver/internal/highlights"
)

// slowCloud is Kobo's reading services with a door: a request of the held
// method announces itself on arrived and waits for release. What it answers
// is fixed before it waits, like an answer already on its way.
type slowCloud struct {
	mu      sync.Mutex
	list    string // the book's annotations
	hold    string // method to hold once
	arrived chan struct{}
	release chan struct{}
}

func (c *slowCloud) set(list, hold string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list, c.hold = list, hold
	c.arrived, c.release = make(chan struct{}), make(chan struct{})
}

func (c *slowCloud) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/checkforchanges") {
		io.WriteString(w, `[]`)
		return
	}
	c.mu.Lock()
	list, held, arrived, release := c.list, c.hold == r.Method, c.arrived, c.release
	if held {
		c.hold = ""
	}
	c.mu.Unlock()
	if held {
		close(arrived)
		<-release
	}
	if r.Method == http.MethodPatch {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	io.WriteString(w, `{"annotations":[`+list+`],"nextPageOffsetToken":null}`)
}

func ann(id string) string {
	return `{"id":"` + id + `","type":"highlight","highlightedText":"` + id + `","clientLastModifiedUtc":"2026-12-20T10:00:00Z"}`
}

func TestUploadOvertakesList(t *testing.T) {
	// The held request (GET: the list is on its way when the Kobo uploads;
	// PATCH: the upload is on its way when the list is asked for), and who
	// asks for the list.
	for _, c := range []struct {
		name, hold string
		background bool // the one-time copy, not the Kobo's own download
	}{
		{"upload during the first copy", "GET", true},
		{"upload during a download", "GET", false},
		{"first copy during an upload", "PATCH", true},
		{"download during an upload", "PATCH", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			cloud := &slowCloud{}
			e, _, _, dev := cloudEnv(t, cloud.serve)
			e.svc.Highlights = &highlights.Service{Store: e.st, Paths: e.paths}
			b := e.addBook(bookSpec{Title: "Alpha"})
			content := e.base(dev) + "/api/v3/content/"
			auth := []string{"Authorization", "Bearer device", "Content-Type", "application/json"}

			patch := func(body string) { e.do("PATCH", content+b.UUID+"/annotations", body, auth...) }
			askList := func() {
				if c.background {
					e.do("POST", content+"checkforchanges", `[{"ContentId":"`+b.UUID+`","etag":"e"}]`, auth...)
				} else {
					e.do("GET", content+b.UUID+"/annotations", "", auth...)
				}
			}
			// state: "" (not there), "kept" or "trash"
			state := func(id string) string {
				var gone bool
				if err := e.st.R.QueryRow("SELECT deleted_at IS NOT NULL FROM annotations WHERE kobo_id = ?", id).Scan(&gone); err != nil {
					return ""
				}
				if gone {
					return "trash"
				}
				return "kept"
			}
			until := func(what string, ok func() bool) {
				t.Helper()
				for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("timed out: %s", what)
					}
				}
			}

			cloud.set("", "")
			patch(`{"updatedAnnotations":[` + ann("deleted") + `,` + ann("stays") + `]}`)

			// "cloud only" was never seen here: it tells when the list is stored.
			cloud.set(ann("deleted")+","+ann("stays")+","+ann("cloud only"), c.hold)
			upload := func() { patch(`{"updatedAnnotations":[` + ann("fresh") + `],"deletedAnnotationIds":["deleted"]}`) }
			first, second := askList, upload
			if c.hold == "PATCH" {
				first, second = upload, askList
			}
			// Also when the test gives up: a request still held would keep the
			// cloud from closing.
			held := cloud.release
			release := sync.OnceFunc(func() { close(held) })
			t.Cleanup(release)
			done := make(chan struct{})
			go func() { defer close(done); first() }()
			select {
			case <-cloud.arrived:
			case <-time.After(5 * time.Second):
				t.Fatalf("the %s never reached the cloud", c.hold)
			}
			second()
			if c.hold == "PATCH" {
				until("the list is stored", func() bool { return state("cloud only") != "" })
			}
			release()
			<-done
			until("the list is stored", func() bool { return state("cloud only") != "" })

			for id, want := range map[string]string{"fresh": "kept", "deleted": "trash", "stays": "kept", "cloud only": "kept"} {
				if got := state(id); got != want {
					t.Errorf("%q: %s, want %s", id, got, want)
				}
			}
			time.Sleep(50 * time.Millisecond) // a wrong mark would come right after the list
			if e.copied(b.ID) {
				t.Error("the book counts as copied, though the list was out of date")
			}

			// The next sync copies the book again, and that list is complete:
			// what is missing in it goes to the trash.
			cloud.set(ann("fresh")+","+ann("stays"), "")
			e.do("POST", content+"checkforchanges", `[{"ContentId":"`+b.UUID+`","etag":"e"}]`, auth...)
			until("the book is copied again", func() bool { return e.copied(b.ID) })
			for id, want := range map[string]string{"fresh": "kept", "deleted": "trash", "stays": "kept", "cloud only": "trash"} {
				if got := state(id); got != want {
					t.Errorf("after the next copy, %q: %s, want %s", id, got, want)
				}
			}
		})
	}
}

// A book copied earlier is copied again when an upload overtook a download.
func TestOvertakenDownloadUnmarks(t *testing.T) {
	e, hl, _, dev := cloudEnv(t, func(w http.ResponseWriter, r *http.Request) {})
	b := e.addBook(bookSpec{Title: "Alpha"})
	if err := e.svc.markCopied(e.ctx, b.ID, "e"); err != nil {
		t.Fatal(err)
	}
	asked := e.svc.askList(b.ID)
	e.svc.beginUpload(b.ID)()
	if _, err := e.svc.storeDownload(e.ctx, dev, b.ID, []byte(`{"annotations":[{"id":"a"}]}`), "e2", "", asked); err != nil {
		t.Fatal(err)
	}
	if calls := hl.list(); len(calls) != 1 || !strings.HasPrefix(calls[0], "merge ") {
		t.Errorf("calls %q, want one merge", calls)
	}
	if e.copied(b.ID) {
		t.Error("still marked as copied")
	}
	// Another book's upload does not matter.
	asked = e.svc.askList(b.ID)
	e.svc.beginUpload(b.ID + 1)()
	if _, err := e.svc.storeDownload(e.ctx, dev, b.ID, []byte(`{"annotations":[{"id":"a"}]}`), "e2", "", asked); err != nil {
		t.Fatal(err)
	}
	if calls := hl.list(); len(calls) != 2 || !strings.HasPrefix(calls[1], "replace ") || !e.copied(b.ID) {
		t.Errorf("calls %q, copied %v", calls, e.copied(b.ID))
	}
}
