package api

// GET /api/books/{bookId}/files/{format}: download a book file (feat/download).

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

func (s *Server) bookFile(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("bookId"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("bad book id"))
		return
	}
	format := r.PathValue("format")
	if format != "epub" && format != "kepub" {
		writeJSON(w, http.StatusBadRequest, errBody("format must be epub or kepub"))
		return
	}
	var title, path string
	var author sql.NullString
	err = s.Store.R.QueryRowContext(r.Context(), `SELECT b.title, f.path,
			(SELECT a.name FROM book_authors ba JOIN authors a ON a.id = ba.author_id
			 WHERE ba.book_id = b.id ORDER BY ba.position, ba.author_id LIMIT 1)
		FROM books b JOIN book_files f ON f.book_id = b.id AND f.format = ?
		WHERE b.id = ?`, format, id).Scan(&title, &path, &author)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, errBody("book %d has no %s file", id, format))
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errBody("internal error"))
		return
	}
	fh, err := s.Store.OpenDownload(r.Context(), s.Paths.Root, id, format, path)
	if err != nil {
		slog.Error(fmt.Sprintf("The %s file of %q is missing on disk.", strings.ToUpper(format), title), "code", "LIB-220", "book", id, "err", err)
		writeJSON(w, http.StatusNotFound, errBody("the file is missing"))
		return
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errBody("internal error"))
		return
	}
	name := downloadName(title, author.String, format)
	if r.Header.Get("Range") == "" {
		slog.Info(fmt.Sprintf("Downloaded %q (%s, %d KB).", title, strings.ToUpper(format), st.Size()/1024), "code", "LIB-120", "book", id)
	}
	w.Header().Set("Content-Type", "application/epub+zip")
	w.Header().Set("Content-Disposition", contentDisposition(name))
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "", st.ModTime(), fh)
}

// downloadName is "Title - Author.epub" (".kepub.epub" for the Kobo
// version), without characters file systems refuse.
func downloadName(title, author, format string) string {
	clean := func(s string) string {
		s = strings.Map(func(r rune) rune {
			switch {
			case strings.ContainsRune(`/\:*?"<>|`, r):
				return ' '
			case unicode.IsControl(r):
				return -1
			}
			return r
		}, s)
		return strings.Trim(strings.Join(strings.Fields(s), " "), ". ")
	}
	base := clean(title)
	if base == "" {
		base = "Book"
	}
	if a := clean(author); a != "" {
		base += " - " + a
	}
	if r := []rune(base); len(r) > 150 {
		base = strings.TrimSpace(string(r[:150]))
	}
	if format == "kepub" {
		return base + ".kepub.epub"
	}
	return base + ".epub"
}

// contentDisposition names the attachment for every browser: an ASCII
// fallback plus the UTF-8 name (RFC 6266).
func contentDisposition(name string) string {
	ascii := strings.Map(func(r rune) rune {
		if r > 126 || r < 32 || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii, url.PathEscape(name))
}
