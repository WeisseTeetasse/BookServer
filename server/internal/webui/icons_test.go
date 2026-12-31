package webui

import (
	"bytes"
	"image/png"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every icon index.html links to is served, with the right type and size. The
// home screen icon must be opaque: iOS shows transparent parts black and
// rounds the corners itself.
func TestIconsAreServed(t *testing.T) {
	t.Run("real server", func(t *testing.T) { testIcons(t, false) })
	t.Run("test server", func(t *testing.T) { testIcons(t, true) })
}

func testIcons(t *testing.T, testServer bool) {
	web := filepath.Join("..", "..", "..", "web")
	index, err := os.ReadFile(filepath.Join(web, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	// Laid out like the build: index.html next to the files from public/.
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(web, "public"))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), index, fs.FileMode(0o644)); err != nil {
		t.Fatal(err)
	}
	h := Handler(dir, testServer)
	served := httptest.NewRecorder()
	h.ServeHTTP(served, httptest.NewRequest(http.MethodGet, "/books/12", nil))
	index = served.Body.Bytes()
	if got := strings.Contains(string(index), "<title>BookServer Test</title>"); served.Code != http.StatusOK || got != testServer {
		t.Fatalf("%d, named as a test server: %v", served.Code, got)
	}

	attr := func(tag, name string) string {
		m := regexp.MustCompile(`\b` + name + `="([^"]*)"`).FindStringSubmatch(tag)
		if m == nil {
			return ""
		}
		return m[1]
	}
	seen := map[string]bool{}
	for _, tag := range regexp.MustCompile(`<link[^>]*>`).FindAllString(string(index), -1) {
		rel, href := attr(tag, "rel"), attr(tag, "href")
		if rel != "icon" && rel != "apple-touch-icon" {
			continue
		}
		seen[rel+" "+filepath.Ext(href)] = true
		if strings.HasPrefix(href, "/icons/test/") != testServer {
			t.Errorf("icon %s", href)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, href, nil))
		if w.Code != http.StatusOK {
			t.Errorf("%s: status %d", href, w.Code)
			continue
		}
		ct := w.Header().Get("Content-Type")
		if filepath.Ext(href) == ".svg" {
			if !strings.HasPrefix(ct, "image/svg+xml") {
				t.Errorf("%s: type %q", href, ct)
			}
			continue
		}
		if ct != "image/png" {
			t.Errorf("%s: type %q", href, ct)
		}
		img, err := png.Decode(bytes.NewReader(w.Body.Bytes()))
		if err != nil {
			t.Errorf("%s: %v", href, err)
			continue
		}
		want := 32
		if rel == "apple-touch-icon" {
			want = 180
			if o, ok := img.(interface{ Opaque() bool }); !ok || !o.Opaque() {
				t.Errorf("%s has transparent parts", href)
			}
		}
		if b := img.Bounds(); b.Dx() != want || b.Dy() != want {
			t.Errorf("%s: %dx%d, want %dx%d", href, b.Dx(), b.Dy(), want, want)
		}
	}
	for _, k := range []string{"icon .svg", "icon .png", "apple-touch-icon .png"} {
		if !seen[k] {
			t.Errorf("index.html links no %q", k)
		}
	}
}
