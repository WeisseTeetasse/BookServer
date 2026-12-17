package hardcover

import "testing"

func TestAutomaticSource(t *testing.T) {
	want := ListSource{Key: SourceWant, Kind: "status"}
	cases := []struct {
		name string
		srcs []ListSource
		out  string
	}{
		{"nothing but want", []ListSource{want}, SourceWant},
		{"up next wins", []ListSource{want, {Key: "list:1", Kind: "list", Name: "Favourites", Own: true}, {Key: "list:2", Kind: "list", Name: "My Upnext", Own: true}}, "list:2"},
		{"first own list", []ListSource{want, {Key: "list:3", Kind: "list", Name: "Followed"}, {Key: "list:4", Kind: "list", Name: "Mine", Own: true}}, "list:4"},
		{"followed only", []ListSource{want, {Key: "list:5", Kind: "list", Name: "Followed"}}, "list:5"},
	}
	for _, c := range cases {
		if got := automaticSource(c.srcs); got != c.out {
			t.Errorf("%s: got %s, want %s", c.name, got, c.out)
		}
	}
}
