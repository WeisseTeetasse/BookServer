package api

import (
	"encoding/json"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

// Deleting books removes them with their files and covers; unknown ids give
// 404 (one book) or are skipped (several), and an empty list is refused.
func TestDeleteBooks(t *testing.T) {
	e := newAPIEnv(t)
	job := e.uploadBooks(map[string][]byte{
		"a.epub": sampleBook("Alpha", "Ann Writer", "", color.RGBA{200, 40, 40, 255}),
		"b.epub": sampleBook("Beta", "Bob Writer", "", color.RGBA{40, 200, 40, 255}),
		"c.epub": sampleBook("Gamma", "Cid Writer", "", color.RGBA{40, 40, 200, 255}),
	})
	var res ImportResult
	remarshal(t, job.Result, &res)
	if len(res.Imported) != 3 {
		t.Fatalf("import: %+v", res)
	}
	ids := map[string]int64{}
	for _, b := range res.Imported {
		ids[b.Title] = b.BookId
	}
	var uuid string
	e.st.R.QueryRow("SELECT uuid FROM books WHERE id = ?", ids["Alpha"]).Scan(&uuid)
	bookDir := filepath.Join(e.paths.Books, uuid)
	if _, err := os.Stat(bookDir); err != nil {
		t.Fatalf("book folder before delete: %v", err)
	}

	e.must(204, "DELETE", fmt.Sprintf("/api/books/%d", ids["Alpha"]), nil, nil)
	e.must(404, "GET", fmt.Sprintf("/api/books/%d", ids["Alpha"]), nil, nil)
	e.must(404, "DELETE", fmt.Sprintf("/api/books/%d", ids["Alpha"]), nil, nil)
	if _, err := os.Stat(bookDir); !os.IsNotExist(err) {
		t.Fatalf("book folder still there: %v", err)
	}
	var authors int
	e.st.R.QueryRow("SELECT count(*) FROM authors WHERE name = 'Ann Writer'").Scan(&authors)
	if authors != 0 {
		t.Fatal("the author of the deleted book is still there")
	}

	var out struct {
		Deleted []int64 `json:"deleted"`
	}
	e.must(200, "POST", "/api/books/delete", map[string]any{"bookIds": []int64{ids["Beta"], ids["Beta"], 999999, ids["Gamma"]}}, &out)
	if fmt.Sprint(out.Deleted) != fmt.Sprint([]int64{ids["Beta"], ids["Gamma"]}) {
		t.Fatalf("deleted: %v", out.Deleted)
	}
	var n int
	e.st.R.QueryRow("SELECT count(*) FROM books").Scan(&n)
	if n != 0 {
		t.Fatalf("%d books left", n)
	}
	e.must(400, "POST", "/api/books/delete", map[string]any{"bookIds": []int64{}}, nil)
}

func remarshal(t *testing.T, in, out any) {
	t.Helper()
	data, err := json.Marshal(in)
	if err == nil {
		err = json.Unmarshal(data, out)
	}
	if err != nil {
		t.Fatal(err)
	}
}
