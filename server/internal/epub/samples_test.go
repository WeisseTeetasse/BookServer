package epub_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bookserver/internal/epub"
)

// TestSampleFiles parses real EPUBs when BOOKSERVER_SAMPLE_EPUBS names a
// folder of them (e.g. BookServer/tmp/sample-epubs); otherwise it skips.
func TestSampleFiles(t *testing.T) {
	dir := os.Getenv("BOOKSERVER_SAMPLE_EPUBS")
	if dir == "" {
		t.Skip("BOOKSERVER_SAMPLE_EPUBS not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.epub"))
	kepubs, _ := filepath.Glob(filepath.Join(dir, "*.kepub"))
	files = append(files, kepubs...)
	if len(files) == 0 {
		t.Fatalf("BOOKSERVER_SAMPLE_EPUBS=%s holds no .epub or .kepub files: nothing would be tested", dir)
	}
	for _, f := range files {
		b, err := epub.Open(f)
		if err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
			continue
		}
		md := b.Metadata
		if strings.TrimSpace(md.Title) == "" || len(md.Authors) == 0 || !b.HasCover() {
			t.Errorf("%s: title %q, %d authors, cover %v", filepath.Base(f), md.Title, len(md.Authors), b.HasCover())
		}
		b.Close()
	}
	t.Logf("%d files", len(files))
}
