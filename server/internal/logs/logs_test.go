package logs

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"bookserver/internal/store"
	"bookserver/internal/store/storetest"
)

// A journal line is the sentence, then the code, ids and details in brackets.
func TestLineIsReadable(t *testing.T) {
	t.Setenv("JOURNAL_STREAM", "8:123")
	var buf bytes.Buffer
	New(&buf, false)
	ctx := WithJob(context.Background(), 9)
	slog.InfoContext(ctx, `Imported "Dune".`, "code", "IMP-110", "book", int64(4), "count", 3)
	slog.Warn("Could not convert", "code", "KEP-210", "err", errors.New("bad zip"), "title", "Two words")
	slog.Debug("hidden at info level", "code", "X-1")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 lines, got %q", buf.String())
	}
	if want := `<6>Imported "Dune". [IMP-110 book=4 job=9 count=3]`; lines[0] != want {
		t.Errorf("line 1:\n got %s\nwant %s", lines[0], want)
	}
	if want := `<4>Warning: Could not convert: bad zip [KEP-210 title="Two words"]`; lines[1] != want {
		t.Errorf("line 2:\n got %s\nwant %s", lines[1], want)
	}
}

// The sink stores entries in the database, filterable by level, area and text.
func TestSinkStoresEntries(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, false)
	st, err := storetest.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var published []Entry
	sink := l.Attach(st, func(es []Entry) { published = append(published, es...) })
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { sink.Run(ctx); close(done) }()

	slog.Info("Kobo synced.", "code", "KOB-110", "device", 2)
	slog.Error("Something broke", "code", "SYS-900", "err", errors.New("boom"))
	stop() // Run writes what is waiting before it returns

	<-done

	rows, err := st.ListLogs(context.Background(), store.LogQuery{MinLevel: int(slog.LevelWarn)})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Message != "Something broke: boom" || rows[0].Area != "server" || rows[0].Code != "SYS-900" {
		t.Fatalf("warn and up: %+v", rows)
	}
	rows, _ = st.ListLogs(context.Background(), store.LogQuery{Areas: []string{"kobo"}, Text: "synced"})
	if len(rows) != 1 || !strings.Contains(rows[0].Details, `"device":"2"`) {
		t.Fatalf("kobo: %+v", rows)
	}
	if len(published) != 2 || published[0].ID == 0 {
		t.Fatalf("published: %+v", published)
	}
}

// A level set in the app is kept in the settings for the next start.
func TestLevelSetting(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf, false)
	st, err := storetest.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := l.SetLevel(context.Background(), st, slog.LevelDebug); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "Log level changed from info to debug.") {
		t.Errorf("change not logged: %q", buf.String())
	}
	l2 := New(&buf, false)
	if err := l2.LoadLevel(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	if l2.Level.Level() != slog.LevelDebug {
		t.Errorf("level not kept: %v", l2.Level.Level())
	}
}

// Every code names one place in the code, and its prefix is a known area.
func TestCodesAreUnique(t *testing.T) {
	re := regexp.MustCompile(`"code",\s*"([A-Z]+-\d+)"`)
	seen := map[string]string{}
	prefixes := map[string]bool{}
	for _, a := range Areas {
		prefixes[a.Prefix] = true
	}
	root := filepath.Join("..", "..") // server/
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		if strings.Contains(path, "devseed") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(src), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue // examples in comments
			}
			for _, m := range re.FindAllStringSubmatch(line, -1) {
				code := m[1]
				if prev, ok := seen[code]; ok {
					t.Errorf("code %s used twice: %s and %s", code, prev, path)
				}
				seen[code] = path
				if p, _, _ := strings.Cut(code, "-"); !prefixes[p] {
					t.Errorf("code %s in %s has no area", code, path)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) < 50 {
		t.Errorf("found only %d codes; is the pattern still right?", len(seen))
	}
}
