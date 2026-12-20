package kobosim

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// A collection keeps only items of the type a Kobo knows; the others are
// reported as a problem.
func TestCollectionItemType(t *testing.T) {
	s := newSim(t, State{Books: map[string]*Book{"u1": {}, "u2": {}}, Tags: map[string]*Tag{}})
	start := time.Now().Add(-time.Second)
	send := func(typ string) {
		t.Helper()
		var e map[string]json.RawMessage
		body := `{"NewTag":{"Tag":{"Id":"t1","Name":"Up Next","Items":[
			{"RevisionId":"u1","Type":"` + typ + `"},{"RevisionId":"u2","Type":"` + typ + `"}]}}}`
		if err := json.Unmarshal([]byte(body), &e); err != nil {
			t.Fatal(err)
		}
		s.Dev.apply(e, &SyncResult{})
	}

	send("ProductRevisionTag")
	if tag := s.Dev.st.Tags["t1"]; tag == nil || tag.Name != "Up Next" || len(tag.Items) != 0 {
		t.Fatalf("wrong item type: %+v, want the collection without books", tag)
	}
	if _, bad := s.Dev.Log.Problems(start); bad != 1 {
		t.Fatalf("%d problems logged, want 1", bad)
	}

	send("ProductRevisionTagItem")
	if tag := s.Dev.st.Tags["t1"]; !slices.Equal(tag.Items, []string{"u1", "u2"}) {
		t.Fatalf("right item type: %+v", tag)
	}
	if _, bad := s.Dev.Log.Problems(start); bad != 1 {
		t.Fatalf("the right type was reported as a problem")
	}
}
