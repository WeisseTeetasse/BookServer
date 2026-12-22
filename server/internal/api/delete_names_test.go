package api

import (
	"encoding/json"
	"testing"
)

// The delete window prints a line per book: two that read the same must come
// with something that sets them apart, and only those.
func TestDeletePreviewDistinguishes(t *testing.T) {
	e := newAPIEnv(t)
	_, err := e.st.W.Exec(`INSERT INTO series(id,name,sort_name) VALUES(701,'Tales','Tales');
 INSERT INTO authors(id,name,sort_name) VALUES(901,'Robin Example','Example');
 INSERT INTO books(id,uuid,title,sort_title,published_date,isbn,publisher,language,series_id,series_index,added_at,updated_at) VALUES
 -- years differ; a curly apostrophe is no difference to the eye
 (1,'u1','Fool''s Errand','a1','2002-05-01','111',NULL,'en',NULL,NULL,'2026-12-01 10:00:00','2026-12-01 10:00:00'),
 (2,'u2','FOOL’S ERRAND','a2','2014',NULL,NULL,'en',NULL,NULL,'2026-12-01 10:00:00','2026-12-01 10:00:00'),
 -- same year, so only the ISBN is worth printing
 (3,'u3','Ship','b1','2003','222',NULL,NULL,NULL,NULL,'2026-12-01 10:00:00','2026-12-01 10:00:00'),
 (4,'u4','Ship','b2','2003','333',NULL,NULL,NULL,NULL,'2026-12-01 10:00:00','2026-12-01 10:00:00'),
 -- one has nothing that the other lacks: both say when they were added
 (5,'u5','Mad Ship','c1','1999',NULL,NULL,'en',NULL,NULL,'2026-12-01 10:00:00','2026-12-01 10:00:00'),
 (6,'u6','Mad Ship','c2',NULL,NULL,NULL,'eng',NULL,NULL,'2026-12-02 11:30:00','2026-12-02 11:30:00'),
 -- nothing differs, also not the minute: numbered in the order added
 (8,'u8','Twins','d1','2001','444','Press','en',NULL,NULL,'2026-12-01 10:00:40','2026-12-01 10:00:00'),
 (7,'u7','Twins','d2','2001','444','press','en',NULL,NULL,'2026-12-01 10:00:10','2026-12-01 10:00:00'),
 -- two volumes under one title
 (9,'u9','Saga','e1','2010',NULL,NULL,NULL,701,1,'2026-12-01 10:00:00','2026-12-01 10:00:00'),
 (10,'u10','Saga','e2','2010',NULL,NULL,NULL,701,2.5,'2026-12-01 10:00:00','2026-12-01 10:00:00'),
 -- same title by another author: the line already differs
 (11,'u11','Ship','f1','2003','222',NULL,NULL,NULL,NULL,'2026-12-01 10:00:00','2026-12-01 10:00:00'),
 (12,'u12','Alone','g1','2003','555',NULL,NULL,NULL,NULL,'2026-12-01 10:00:00','2026-12-01 10:00:00');
 INSERT INTO book_authors(book_id,author_id,position) VALUES(11,901,0)`)
	if err != nil {
		t.Fatal(err)
	}
	var preview PreviewDeleteBooks200JSONResponse
	e.must(200, "POST", "/api/books/delete-preview", map[string]any{"bookIds": []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}}, &preview)
	got := map[int64]string{}
	for _, b := range preview.Books {
		if b.Distinguish != nil {
			data, err := json.Marshal(b.Distinguish)
			if err != nil {
				t.Fatal(err)
			}
			got[b.Id] = string(data)
		}
	}
	want := map[int64]string{
		1:  `{"year":"2002"}`,
		2:  `{"year":"2014"}`,
		3:  `{"isbn":"222"}`,
		4:  `{"isbn":"333"}`,
		5:  `{"addedAt":"2026-12-01T10:00:00Z","year":"1999"}`,
		6:  `{"addedAt":"2026-12-02T11:30:00Z"}`,
		7:  `{"copy":1}`,
		8:  `{"copy":2}`,
		9:  `{"series":{"index":1,"name":"Tales"}}`,
		10: `{"series":{"index":2.5,"name":"Tales"}}`,
	}
	for id := int64(1); id <= 12; id++ {
		if !sameJSON(t, got[id], want[id]) {
			t.Errorf("book %d: got %s, want %s", id, got[id], want[id])
		}
	}
}

func sameJSON(t *testing.T, a, b string) bool {
	t.Helper()
	if a == "" || b == "" {
		return a == b
	}
	var x, y any
	if err := json.Unmarshal([]byte(a), &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(b), &y); err != nil {
		t.Fatal(err)
	}
	xs, _ := json.Marshal(x)
	ys, _ := json.Marshal(y)
	return string(xs) == string(ys)
}
