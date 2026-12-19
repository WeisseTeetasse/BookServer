package offline

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Only this machine is local; names that merely look like it are not.
func TestIsLocal(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1": true, "127.8.9.1": true, "localhost": true, "LOCALHOST": true, "::1": true,
		"api.hardcover.app": false, "storeapi.kobo.com": false, "10.0.0.5": false, "0.0.0.0": false,
		"localhost.example.com": false, "127.0.0.1.example.com": false, "": false,
	} {
		if got := isLocal(host); got != want {
			t.Errorf("isLocal(%q) = %v, want %v", host, got, want)
		}
	}
}

type closeRecorder struct {
	io.Reader
	closed bool
}

func (c *closeRecorder) Close() error { c.closed = true; return nil }

// Local fakes are reached, even with a proxy set; other hosts are refused
// and noted without the query.
func TestTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/away" {
			http.Redirect(w, r, "https://api.example.invalid/next", http.StatusFound)
			return
		}
		io.WriteString(w, "fake")
	}))
	defer srv.Close()
	g := New()
	c := &http.Client{Transport: g}

	res, err := c.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "fake" || len(g.Refused()) != 0 {
		t.Fatalf("local: %q, refused %v", body, g.Refused())
	}

	rb := &closeRecorder{Reader: strings.NewReader("x")}
	if res, err := c.Post("https://api.example.invalid/v1/graphql?token=secret", "text/plain", rb); err == nil {
		res.Body.Close()
		t.Fatal("another host was reached")
	}
	if !rb.closed {
		t.Error("request body left open")
	}
	// A local answer cannot send the client elsewhere.
	if res, err := c.Get(srv.URL + "/away"); err == nil {
		res.Body.Close()
		t.Fatal("followed a redirect to another host")
	}
	want := "[POST https://api.example.invalid/v1/graphql GET https://api.example.invalid/next]"
	if got := fmt.Sprint(g.Refused()); got != want {
		t.Errorf("refused %s, want %s", got, want)
	}
}

type runFunc func() int

func (f runFunc) Run() int { return f() }

// A refused request fails the run even when the tests passed and swallowed
// the error; a failing run keeps its code; the default transport comes back.
func TestMainFailsOnRefusedRequest(t *testing.T) {
	old := http.DefaultTransport
	get := func() {
		if res, err := (&http.Client{}).Get("https://api.example.invalid/"); err == nil {
			res.Body.Close()
		}
	}
	for _, tc := range []struct {
		name string
		run  runFunc
		want int
	}{
		{"nothing refused", func() int { return 0 }, 0},
		{"refused", func() int { get(); return 0 }, 1},
		{"tests failed", func() int { return 2 }, 2},
		{"both", func() int { get(); return 2 }, 2},
	} {
		if got := Main(tc.run); got != tc.want {
			t.Errorf("%s: exit code %d, want %d", tc.name, got, tc.want)
		}
	}
	if http.DefaultTransport != old {
		t.Error("default transport not restored")
	}
}

// recorder is a testing.TB that keeps its failures and cleanups.
type recorder struct {
	testing.TB
	errors   []string
	cleanups []func()
}

func (r *recorder) Helper()          {}
func (r *recorder) Cleanup(f func()) { r.cleanups = append(r.cleanups, f) }
func (r *recorder) Errorf(format string, a ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, a...))
}

// Watch blames a test only for requests refused while it ran.
func TestWatch(t *testing.T) {
	get := func() {
		if res, err := http.Get("https://api.example.invalid/"); err == nil {
			res.Body.Close()
		}
	}
	Main(runFunc(func() int {
		get() // an earlier test's
		quiet, noisy := &recorder{}, &recorder{}
		Watch(quiet)
		quiet.cleanups[0]()
		Watch(noisy)
		get()
		noisy.cleanups[0]()
		if len(quiet.errors) != 0 || len(noisy.errors) != 1 {
			t.Errorf("quiet %v, noisy %v", quiet.errors, noisy.errors)
		}
		return 0
	}))
}
