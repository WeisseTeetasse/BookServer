// Package offline keeps tests off the network. A test package turns it on
// in its TestMain; from then on any request to another machine is refused
// and fails the run, while local fakes (httptest) work as usual.
//
// It replaces http.DefaultTransport, which every HTTP client in the server
// uses unless it is given a transport of its own. Only tests import it.
package offline

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
)

// Transport passes requests to this machine on and refuses all others.
type Transport struct {
	local *http.Transport

	mu      sync.Mutex
	refused []string
}

// New returns a guard. It never uses a proxy: a proxy on this machine could
// carry a request out.
func New() *Transport {
	tr := &http.Transport{}
	if d, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = d.Clone()
	}
	tr.Proxy = nil
	return &Transport{local: tr}
}

func (g *Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if isLocal(r.URL.Hostname()) {
		return g.local.RoundTrip(r)
	}
	// Without the query: it may hold a token.
	what := fmt.Sprintf("%s %s://%s%s", r.Method, r.URL.Scheme, r.URL.Host, r.URL.Path)
	g.mu.Lock()
	g.refused = append(g.refused, what)
	g.mu.Unlock()
	if r.Body != nil {
		r.Body.Close() // a RoundTripper must, also on errors
	}
	return nil, fmt.Errorf("offline tests: refused %s", what)
}

// CloseIdleConnections is what httptest.Server.Close looks for on the
// default transport.
func (g *Transport) CloseIdleConnections() { g.local.CloseIdleConnections() }

// Refused lists the refused requests so far.
func (g *Transport) Refused() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.refused...)
}

func isLocal(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Main runs a package's tests behind the guard:
//
//	func TestMain(m *testing.M) { os.Exit(offline.Main(m)) }
//
// The run fails if any request was refused, even if the code under test
// handled the error, and also for requests from background work that no
// single test can be blamed for.
func Main(m interface{ Run() int }) int {
	g := New()
	old := http.DefaultTransport
	http.DefaultTransport = g
	defer func() { http.DefaultTransport = old }()
	code := m.Run()
	if refused := g.Refused(); len(refused) > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: tests tried to reach other machines:\n\t%s\n", strings.Join(refused, "\n\t"))
		if code == 0 {
			code = 1
		}
	}
	return code
}

// Watch fails t if a request is refused before t ends, so the failure names
// the test. Call it first in a fixture: it then checks after the fixture's
// background work has stopped. Tests running in parallel share the guard;
// leave those to Main.
func Watch(t testing.TB) {
	t.Helper()
	g, ok := http.DefaultTransport.(*Transport)
	if !ok {
		t.Fatal("offline.Watch: this package's TestMain does not call offline.Main")
	}
	before := len(g.Refused())
	t.Cleanup(func() {
		for _, r := range g.Refused()[before:] {
			t.Errorf("request to another machine: %s", r)
		}
	})
}
