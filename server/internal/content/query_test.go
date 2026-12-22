package content

import (
	"strings"
	"testing"
)

func render(ps []Part) string {
	var b strings.Builder
	for _, p := range ps {
		if p.Hit {
			b.WriteString("[" + p.Text + "]")
		} else {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

func TestParseQuery(t *testing.T) {
	for q, want := range map[string]string{
		`dragon`:             `"dragon"*`,
		`dragon `:            `"dragon"`,
		`Brontë sisters`:     `"bronte" "sisters"*`,
		`"she said nothing"`: `"she said nothing"`,
		`"she said" nothing`: `"she said" "nothing"*`,
		`fire "and blood`:    `"fire" "and blood"`,
	} {
		if got := MatchExpr(q); got != want {
			t.Errorf("%q: got %s, want %s", q, got, want)
		}
	}
}

func TestSnippets(t *testing.T) {
	text := "It was late.\nThe dragon slept on its gold, and nobody said anything. Dragons, she said nothing more."
	ss, n := ParseQuery("dragon").snippetsIn(text, 2, false)
	if n != 2 || len(ss) != 1 {
		t.Fatalf("got %d matches, %d snippets", n, len(ss))
	}
	if got := render(ss[0].parts); got != "It was late. The [dragon] slept on its gold, and nobody said anything. [Dragons], she said nothing more." {
		t.Errorf("snippet %q", got)
	}
	ss, n = ParseQuery(`"she said nothing"`).snippetsIn(text, 2, false)
	if n != 1 || !strings.Contains(render(ss[0].parts), "[she said nothing]") {
		t.Errorf("phrase: %d %q", n, render(ss[0].parts))
	}
	long := strings.Repeat("word ", 50) + "needle " + strings.Repeat("hay ", 50)
	ss, _ = ParseQuery("needle ").snippetsIn(long, 1, false)
	got := render(ss[0].parts)
	if !strings.HasPrefix(got, "… word") || !strings.HasSuffix(got, "hay …") || !strings.Contains(got, "[needle]") {
		t.Errorf("long: %q", got)
	}
}

func TestSnippetsInOrder(t *testing.T) {
	text := "She ran. " + strings.Repeat("filler ", 60) + "She said nothing at all. " + strings.Repeat("filler ", 60) + "Later she said nothing again."
	ss, n := ParseQuery("she said nothing ").snippetsIn(text, 10, true)
	if n != 2 || len(ss) != 2 {
		t.Fatalf("got %d passages, %d snippets", n, len(ss))
	}
	ss, _ = ParseQuery("ran nothing ").snippetsIn(text, 1, false)
	if len(ss) != 1 {
		t.Fatalf("best: %d", len(ss))
	}
}
