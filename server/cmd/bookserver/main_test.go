package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// docs/architecture.md "Running another UI": -cors allows the API to be
// used from another origin; without it no CORS headers are sent at all.
func TestCORS(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) })
	for _, tc := range []struct {
		name       string
		origins    []string
		method     string
		origin     string
		wantAllow  string
		wantStatus int
	}{
		{"off", nil, "GET", "https://other-ui.example", "", http.StatusTeapot},
		{"allowed origin", []string{"https://other-ui.example"}, "GET", "https://other-ui.example", "https://other-ui.example", http.StatusTeapot},
		{"spaces in the list", []string{" https://a.example", "https://b.example "}, "GET", "https://b.example", "https://b.example", http.StatusTeapot},
		{"other origin", []string{"https://other-ui.example"}, "GET", "https://evil.example", "", http.StatusTeapot},
		{"any origin", []string{"*"}, "GET", "https://x.example", "https://x.example", http.StatusTeapot},
		{"preflight", []string{"*"}, "OPTIONS", "https://x.example", "https://x.example", http.StatusNoContent},
		{"preflight from a refused origin", []string{"https://a.example"}, "OPTIONS", "https://x.example", "", 0},
		{"same-origin request", []string{"*"}, "GET", "", "", http.StatusTeapot},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/api/books", nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			withCORS(tc.origins, ok).ServeHTTP(rec, req)
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != tc.wantAllow {
				t.Errorf("Allow-Origin %q, want %q", got, tc.wantAllow)
			}
			if tc.wantStatus != 0 && rec.Code != tc.wantStatus {
				t.Errorf("status %d, want %d", rec.Code, tc.wantStatus)
			}
			if tc.wantAllow != "" && rec.Header().Get("Vary") != "Origin" {
				t.Error("missing Vary: Origin")
			}
			// The SSE client sends Last-Event-ID; JSON bodies need Content-Type.
			if tc.method == "OPTIONS" && tc.wantAllow != "" {
				if h := rec.Header().Get("Access-Control-Allow-Headers"); h != "Content-Type, Last-Event-ID" {
					t.Errorf("Allow-Headers %q", h)
				}
			}
		})
	}
}

// The request logger must not hide the handler's status, and must keep the
// writer's Flush reachable: the event stream depends on it.
func TestLogRequestsKeepsStatusAndFlush(t *testing.T) {
	var flushed bool
	h := logRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		if err := http.NewResponseController(w).Flush(); err == nil {
			flushed = true
		}
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/books", nil))
	if rec.Code != http.StatusInternalServerError || !flushed {
		t.Fatalf("status %d, flushed %v", rec.Code, flushed)
	}

	sw := &statusWriter{ResponseWriter: httptest.NewRecorder(), status: http.StatusOK}
	sw.WriteHeader(http.StatusNotFound)
	sw.WriteHeader(http.StatusOK) // a second call does not change what was sent
	if sw.status != http.StatusNotFound {
		t.Fatalf("status %d after two WriteHeader calls", sw.status)
	}
	sw = &statusWriter{ResponseWriter: httptest.NewRecorder(), status: http.StatusOK}
	sw.Write([]byte("x")) // an implicit 200
	sw.WriteHeader(http.StatusTeapot)
	if sw.status != http.StatusOK {
		t.Fatalf("status %d after Write then WriteHeader", sw.status)
	}
}

// docs/architecture.md "Data folder": `.lock` prevents two servers on one
// folder; the lock is free again once the first server stops.
func TestLockDataDir(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockDataDir(dir); err == nil {
		t.Fatal("a second server got the lock")
	}
	unlock()
	unlock2, err := lockDataDir(dir)
	if err != nil {
		t.Fatalf("lock not free after unlock: %v", err)
	}
	unlock2()
}

// Settings come from flags with environment defaults (README/Docker).
func TestEnvDefaults(t *testing.T) {
	t.Setenv("BOOKSERVER_TEST_STR", "")
	t.Setenv("BOOKSERVER_TEST_INT", "x")
	if env("BOOKSERVER_TEST_STR", "def") != "def" || envInt("BOOKSERVER_TEST_INT", 2) != 2 {
		t.Fatal("empty or invalid values must fall back to the default")
	}
	t.Setenv("BOOKSERVER_TEST_STR", "set")
	t.Setenv("BOOKSERVER_TEST_INT", "4")
	if env("BOOKSERVER_TEST_STR", "def") != "set" || envInt("BOOKSERVER_TEST_INT", 2) != 4 {
		t.Fatal("set values are ignored")
	}
}
