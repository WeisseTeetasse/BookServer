package api

import (
	"fmt"
	"testing"
)

// The time read in a deleted book stays in all reading time, also when it was
// only read in the web reader; a look still counts for nothing.
func TestDeleteBookReadOnTheWeb(t *testing.T) {
	e := newAPIEnv(t)
	if _, err := e.st.W.Exec(`INSERT INTO books(id,uuid,title,sort_title,added_at,updated_at) SELECT value,'u'||value,'T'||value,'T'||value,current_timestamp,current_timestamp FROM json_each('[1,2,3]');
 INSERT INTO kobo_reading(book_id,status,spent_minutes,web_minutes,look_minutes,last_modified) VALUES
  (1,'Reading',30,20,4,current_timestamp),(2,'Reading',NULL,15,0,current_timestamp),(3,'',NULL,8,8,current_timestamp)`); err != nil {
		t.Fatal(err)
	}
	all := func(label string) {
		t.Helper()
		st, err := e.srv.Home.Stats(t.Context(), 30)
		if err != nil || st.KoboMinutesAll != 46+15 {
			t.Errorf("%s: %d min in all, %v; want 61", label, st.KoboMinutesAll, err)
		}
	}
	all("before")
	for id := 1; id <= 3; id++ {
		e.must(200, "POST", "/api/books/delete", map[string]any{"bookIds": []int{id}}, nil)
		all(fmt.Sprintf("book %d deleted", id))
	}
}
