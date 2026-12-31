// Package webui serves the default UI. The build copies web/dist into
// webui/dist so it is embedded in the binary; another UI can be served from
// a folder instead (-ui-dir), or hosted anywhere else against the API.
package webui

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
)

//go:embed all:dist
var embedded embed.FS

// Handler serves a single-page app: real files as they are, any other path
// gets index.html so client-side routes work on reload. A test server shows
// other icons and another name, to tell it from the real one at a glance.
func Handler(dir string, testServer bool) http.Handler {
	var root fs.FS
	if dir != "" {
		root = os.DirFS(dir)
	} else {
		root, _ = fs.Sub(embedded, "dist")
	}
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := fs.Stat(root, "index.html"); err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("BookServer is running, but no web UI is installed. The API is at /api/.\n"))
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if st, err := fs.Stat(root, p); err != nil || st.IsDir() {
			if path.Ext(p) != "" && !strings.HasSuffix(p, ".html") {
				http.NotFound(w, r) // a missing asset, not a route
				return
			}
			r.URL.Path = "/"
			p = "index.html"
		}
		if strings.HasPrefix(p, "assets/") {
			// Vite puts a content hash in every asset name.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if testServer && p == "index.html" {
			page, err := fs.ReadFile(root, p)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			// The top bar takes its icon from this page's links too.
			page = bytes.ReplaceAll(page, []byte(`"/icons/`), []byte(`"/icons/test/`))
			page = bytes.ReplaceAll(page, []byte(`content="BookServer"`), []byte(`content="BookServer Test"`))
			page = bytes.ReplaceAll(page, []byte(`<title>BookServer<`), []byte(`<title>BookServer Test<`))
			http.ServeContent(w, r, p, time.Time{}, bytes.NewReader(page))
			return
		}
		files.ServeHTTP(w, r)
	})
}
