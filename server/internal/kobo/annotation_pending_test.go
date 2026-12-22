package kobo

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"bookserver/internal/highlights"
)

// pendingEnv is a Kobo with one book whose cloud refuses uploads while
// refuse is set, and lists what list says.
type pendingEnv struct {
	t      *testing.T
	e      *env
	url    string
	bookID int64
	refuse bool
	list   []string
}

func newPendingEnv(t *testing.T, list ...string) *pendingEnv {
	t.Helper()
	p := &pendingEnv{t: t, list: list}
	e, _, _, dev := cloudEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PATCH" {
			anns := make([]string, len(p.list))
			for i, id := range p.list {
				anns[i] = ann(id)
			}
			io.WriteString(w, `{"annotations":[`+strings.Join(anns, ",")+`]}`)
			return
		}
		if p.refuse {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	b := e.addBook(bookSpec{Title: "Alpha"})
	p.e, p.bookID, p.url = e, b.ID, e.base(dev)+"/api/v3/content/"+b.UUID+"/annotations"
	p.restart()
	return p
}

// restart replaces the highlights service: only the database remembers.
func (p *pendingEnv) restart() {
	p.e.svc.Highlights = &highlights.Service{Store: p.e.st, Paths: p.e.paths}
}

func (p *pendingEnv) do(method, body string, want int) {
	p.t.Helper()
	if r, _ := p.e.do(method, p.url, body, "Authorization", "Bearer device", "Content-Type", "application/json"); r.StatusCode != want {
		p.t.Fatalf("%s: status %d, want %d", method, r.StatusCode, want)
	}
}

func (p *pendingEnv) shown(when, want string) {
	p.t.Helper()
	var got string
	if err := p.e.st.R.QueryRow(`SELECT COALESCE(group_concat(kobo_id, ' '), '') FROM
		(SELECT kobo_id FROM annotations WHERE deleted_at IS NULL ORDER BY kobo_id)`).Scan(&got); err != nil {
		p.t.Fatal(err)
	}
	if got != want {
		p.t.Errorf("%s: highlights %q, want %q", when, got, want)
	}
}

// A new highlight the cloud refused is not in its list. It stays here all
// the same, while the rest of the book follows the list; once the cloud has
// it, it does too.
func TestRefusedUploadStays(t *testing.T) {
	p := newPendingEnv(t, "stays")
	p.do("PATCH", `{"updatedAnnotations":[`+ann("older")+`]}`, 204)
	p.refuse = true
	p.do("PATCH", `{"updatedAnnotations":[`+ann("fresh")+`]}`, 503)
	p.do("GET", "", 200)
	p.shown("list without it", "fresh stays") // "older" was deleted elsewhere
	p.restart()
	p.do("GET", "", 200)
	p.shown("after a restart", "fresh stays")

	p.refuse = false
	p.do("PATCH", `{"updatedAnnotations":[`+ann("fresh")+`]}`, 204)
	p.shown("sent again", "fresh stays")
	p.do("GET", "", 200)
	p.shown("deleted elsewhere after that", "stays")
}

// The cloud can have taken an upload although its answer got lost: then its
// list says so, and the highlight follows the list from there on.
func TestListConfirmsAnUpload(t *testing.T) {
	p := newPendingEnv(t, "fresh", "stays")
	p.refuse = true
	p.do("PATCH", `{"updatedAnnotations":[`+ann("fresh")+`]}`, 503)
	p.do("GET", "", 200)
	p.shown("in the list", "fresh stays")
	p.list = []string{"stays"}
	p.do("GET", "", 200)
	p.shown("no longer in the list", "stays")
}

// A deletion the cloud refused is still in its list. It does not come back.
func TestRefusedDeletionStays(t *testing.T) {
	p := newPendingEnv(t, "gone", "stays")
	p.do("GET", "", 200)
	p.shown("copied", "gone stays")
	p.refuse = true
	p.do("PATCH", `{"deletedAnnotationIds":["gone"]}`, 503)
	p.restart()
	p.do("GET", "", 200)
	p.shown("list with it", "stays")

	// Once the list lacks it, it is through; made again elsewhere it shows.
	p.list = []string{"stays"}
	p.do("GET", "", 200)
	p.list = []string{"gone", "stays"}
	p.do("GET", "", 200)
	p.shown("made again", "gone stays")
}

// A list in pages that an upload overtook at its first page is not complete
// because its last page was quiet.
func TestOvertakenFirstPage(t *testing.T) {
	e, _, _, dev := cloudEnv(t, func(http.ResponseWriter, *http.Request) {})
	e.svc.Highlights = &highlights.Service{Store: e.st, Paths: e.paths}
	b := e.addBook(bookSpec{Title: "Alpha"})
	page := func(id, next, token string, asked listMark) {
		t.Helper()
		if _, err := e.svc.storeDownload(e.ctx, dev, b.ID, []byte(`{"annotations":[`+ann(id)+`],"nextPageOffsetToken":"`+next+`"}`), "e", token, asked); err != nil {
			t.Fatal(err)
		}
	}
	asked := e.svc.askList(b.ID)
	e.svc.beginUpload(b.ID)()
	page("a", "second", "", asked)
	page("b", "", "second", e.svc.askList(b.ID))
	if e.copied(b.ID) {
		t.Error("counts as copied although an upload overtook the first page")
	}
	page("a", "second", "", e.svc.askList(b.ID))
	page("b", "", "second", e.svc.askList(b.ID))
	if !e.copied(b.ID) {
		t.Error("a quiet list in two pages does not count as copied")
	}
}
