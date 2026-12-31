package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every app address, the settings pages and the old addresses that only
// redirect in the browser, gets index.html on a reload; missing assets 404.
func TestRoutesServeTheApp(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><div id=root></div>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "app-1a2b.js"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := Handler(dir, false)
	get := func(p string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		return w
	}
	for _, p := range []string{"/", "/settings", "/settings/kobo", "/settings/hardcover", "/settings/activity",
		"/settings/log?area=kobo", "/jobs", "/log?job=4&level=debug", "/activity", "/kobo", "/sync", "/books/12"} {
		w := get(p)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "id=root") || w.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: %d %q cache=%q", p, w.Code, w.Body.String(), w.Header().Get("Cache-Control"))
		}
	}
	if w := get("/assets/app-1a2b.js"); w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("asset: %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	if w := get("/assets/gone-9z.js"); w.Code != 404 {
		t.Errorf("missing asset: %d, want 404", w.Code)
	}
}
