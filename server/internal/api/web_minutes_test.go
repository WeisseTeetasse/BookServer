package api

import (
	"encoding/json"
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

// The look back as the API sends it: days as dates, figures that are not
// there left out.
func TestBookStatsLookBack(t *testing.T) {
	e := newAPIEnv(t)
	if _, err := e.st.W.Exec(`INSERT INTO books(id,uuid,title,sort_title,page_count,cover_version,added_at,updated_at) VALUES(1,'u1','T','T',100,1,current_timestamp,current_timestamp);
 INSERT INTO reading_states(book_id,status,started_at,finished_at,updated_at) VALUES(1,'read','2026-06-01T10:00:00Z','2026-06-03T10:00:00Z',current_timestamp);
 INSERT INTO listened_books(book_id,listened,updated_at) VALUES(1,0,current_timestamp);
 INSERT INTO cover_palettes(book_id,cover_version,colors,accent) VALUES(1,1,'[]','#885900');
 INSERT INTO reading_log(source,at,book_id,progress_was,progress,minutes) VALUES
  ('library','2026-06-01T10:00:00Z',1,0,0.6,90),('library','2026-06-03T10:00:00Z',1,0.6,1,50)`); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Accent       string
		MinutesSpent int
		LookBack     json.RawMessage
	}
	e.must(200, "GET", "/api/books/1/stats", nil, &got)
	want := `{"days":[{"day":"2026-06-01","minutes":90,"pages":60},{"day":"2026-06-03","minutes":50,"pages":40}],` +
		`"fastestDay":{"day":"2026-06-01","minutes":90,"pages":60},"longestDay":{"day":"2026-06-01","minutes":90,"pages":60},"pagesPerHour":40,"timed":true}`
	if string(got.LookBack) != want || got.Accent != "#885900" || got.MinutesSpent != 140 {
		t.Errorf("accent %s, %d min, look back\n%s\nwant\n%s", got.Accent, got.MinutesSpent, got.LookBack, want)
	}
}
