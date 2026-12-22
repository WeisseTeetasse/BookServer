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

func TestDeleteLinkedBookStats(t *testing.T) {
	e := newAPIEnv(t)
	_, err := e.st.W.Exec(`INSERT INTO books(id,uuid,title,sort_title,hardcover_id,page_count,added_at,updated_at)
 VALUES(101,'a','A','A',18,200,current_timestamp,current_timestamp),(102,'b','B','B',18,200,current_timestamp,current_timestamp);
 INSERT INTO reading_states(book_id,status,progress,updated_at) VALUES(101,'read',0.25,current_timestamp);
 INSERT INTO kobo_reading(book_id,status,spent_minutes,look_minutes,last_modified) VALUES(101,'Reading',47,7,current_timestamp);
 INSERT INTO reading_log(source,book_id,minutes,at) VALUES('library',101,12,current_timestamp)`)
	if err != nil {
		t.Fatal(err)
	}
	var preview PreviewDeleteBooks200JSONResponse
	e.must(200, "POST", "/api/books/delete-preview", map[string]any{"bookIds": []int{101}}, &preview)
	if !preview.Linked || !preview.Read {
		t.Fatal(preview)
	}
	// Every book is named, by title, with its authors in order; unknown ids are left out.
	if _, err := e.st.W.Exec(`INSERT INTO authors(id,name,sort_name) VALUES(901,'Zoe First','First'),(902,'Abe Second','Second');
 INSERT INTO book_authors(book_id,author_id,position) VALUES(102,902,1),(102,901,0)`); err != nil {
		t.Fatal(err)
	}
	e.must(200, "POST", "/api/books/delete-preview", map[string]any{"bookIds": []int{102, 999999, 101}}, &preview)
	if got := fmt.Sprint(preview.Books); got != "[{[] <nil> 101 A} {[Zoe First Abe Second] <nil> 102 B}]" {
		t.Fatal(got)
	}
	before, err := e.srv.Home.Stats(t.Context(), 30)
	if err != nil {
		t.Fatal(err)
	}
	var out DeleteBooks200JSONResponse
	for _, id := range []int{101, 102, 102} {
		e.must(200, "POST", "/api/books/delete", map[string]any{"bookIds": []int{id}}, &out)
		if (len(out.HardcoverQueued) > 0) != (id == 102 && len(out.Deleted) > 0) {
			t.Fatal(out)
		}
	}
	after, err := e.srv.Home.Stats(t.Context(), 30)
	if err != nil || after.KoboMinutesAll != 40 || fmt.Sprint(before.Days) != fmt.Sprint(after.Days) {
		t.Fatal(before.Days, after.Days, after.KoboMinutesAll, err)
	}
}
