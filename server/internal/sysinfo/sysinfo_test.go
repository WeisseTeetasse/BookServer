package sysinfo

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"testing"
	"testing/fstest"
	"time"

	buildinfo "bookserver"
	"bookserver/internal/config"
	"bookserver/internal/store"
)

func collector(t *testing.T, root fstest.MapFS) *Collector {
	t.Helper()
	paths := config.NewPaths(t.TempDir())
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &Collector{Store: st, Paths: paths, Build: "abc1234", StartedAt: time.Now().Add(-time.Hour), Root: root, Sample: time.Millisecond}
}

func file(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }

func TestCollectReadsTheComputer(t *testing.T) {
	c := collector(t, fstest.MapFS{
		".dockerenv":                           file(""),
		"proc/device-tree/model":               file("Raspberry Pi 4 Model B Rev 1.4\x00"),
		"proc/self/status":                     file("Name:\tbookserver\nVmHWM:\t  2048 kB\nVmRSS:\t  1024 kB\n"),
		"proc/meminfo":                         file("MemTotal:        3884 kB\nMemFree: 1 kB\nMemAvailable:    2000 kB\n"),
		"proc/loadavg":                         file("0.50 0.25 0.10 1/200 999\n"),
		"proc/uptime":                          file("90061.5 1000.0\n"),
		"sys/class/thermal/thermal_zone0/type": file("acpitz\n"),
		"sys/class/thermal/thermal_zone0/temp": file("32000\n"),
		"sys/class/thermal/thermal_zone1/type": file("cpu-thermal\n"),
		"sys/class/thermal/thermal_zone1/temp": file("48312\n"),
		"proc/stat":                            file("cpu  10 0 10 80 0 0 0 0 0 0\ncpu0 1 2 3\n"),
	})
	got, err := c.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a, m := got.App, got.Machine
	if a.Version != buildinfo.Release || a.Build != "abc1234" || !a.Container || a.Uptime < time.Hour {
		t.Errorf("app: %+v", a)
	}
	if a.MemoryBytes == nil || *a.MemoryBytes != 1024*1024 || a.PeakMemoryBytes == nil || *a.PeakMemoryBytes != 2048*1024 {
		t.Errorf("app memory: %v %v", a.MemoryBytes, a.PeakMemoryBytes)
	}
	if m.Model != "Raspberry Pi 4 Model B Rev 1.4" {
		t.Errorf("model: %q", m.Model)
	}
	if m.MemoryTotalBytes == nil || *m.MemoryTotalBytes != 3884*1024 || *m.MemoryAvailableBytes != 2000*1024 {
		t.Errorf("memory: %v %v", m.MemoryTotalBytes, m.MemoryAvailableBytes)
	}
	if len(m.Load) != 3 || m.Load[0] != 0.5 || m.Load[2] != 0.1 {
		t.Errorf("load: %v", m.Load)
	}
	if m.TemperatureC == nil || *m.TemperatureC != 48.312 {
		t.Errorf("temperature: %v", m.TemperatureC)
	}
	if m.Uptime == nil || *m.Uptime != 90061500*time.Millisecond {
		t.Errorf("uptime: %v", m.Uptime)
	}
	// The counters do not move, so there is no share of the computer to tell.
	if p, err := c.Processor(context.Background()); err != nil || p.MachinePercent != nil || p.AppPercent == nil {
		t.Errorf("processor with standing counters: %+v, %v", p, err)
	}
}

func TestCollectLeavesUnreadableNumbersOut(t *testing.T) {
	got, err := collector(t, fstest.MapFS{}).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m := got.Machine
	if got.App.Container || got.App.MemoryBytes != nil || m.Model != "" || m.Load != nil ||
		m.MemoryTotalBytes != nil || m.TemperatureC != nil || m.Uptime != nil {
		t.Errorf("made up numbers: app %+v, machine %+v", got.App, m)
	}
	if m.Cores < 1 {
		t.Errorf("own numbers missing: %+v %+v", got.App, m)
	}
}

func TestCPUTicks(t *testing.T) {
	// user nice system idle iowait irq softirq steal guest guest_nice
	busy, all, ok := cpuTicks(fstest.MapFS{"proc/stat": file("cpu  1 2 3 40 5 6 7 8 9 10\n")})
	if !ok || busy != 1+2+3+6+7+8 || all != 72 {
		t.Errorf("busy %d, all %d, %v", busy, all, ok)
	}
}

func TestCollectCountsTheDataFolderAndTheLibrary(t *testing.T) {
	c := collector(t, fstest.MapFS{})
	write := func(rel string, n int) {
		p := filepath.Join(c.Paths.Root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("books/a/one.epub", 1000)
	write("books/a/one.kepub.epub", 500)
	write("covers/a/full.jpg", 30)
	write("content.db", 20)
	write("content.db-wal", 2)
	write("incoming/x.epub", 7)
	now := time.Now().UTC()
	if _, err := c.Store.W.Exec(`
		INSERT INTO books (id, uuid, title, sort_title, added_at, updated_at) VALUES (1, 'a', 'One', 'One', ?1, ?1);
		INSERT INTO authors (name, sort_name) VALUES ('A', 'A');
		INSERT INTO series (name, sort_name) VALUES ('S', 'S');
		INSERT INTO book_files (book_id, format, path, size, sha256, created_at) VALUES (1, 'epub', 'books/a/one.epub', 1000, 'x', ?1), (1, 'kepub', 'books/a/one.kepub.epub', 500, 'y', ?1);
		INSERT INTO kepub_status (book_id, source_sha256, meta_hash, converter, updated_at, contents_filled) VALUES (1, 'x', 'm', 'c', ?1, 1);
		INSERT INTO annotations (kobo_id, book_id, kind, kobo_json, kobo_modified_at, created_at, updated_at) VALUES ('h', 1, 'highlight', '{}', ?1, ?1, ?1), ('b', 1, 'bookmark', '{}', ?1, ?1, ?1);
		INSERT INTO annotations (kobo_id, book_id, kind, kobo_json, kobo_modified_at, created_at, updated_at, deleted_at) VALUES ('t', 1, 'note', '{}', ?1, ?1, ?1, ?1);`, now); err != nil {
		t.Fatal(err)
	}
	got, err := c.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s := got.Storage
	if s.BooksBytes != 1500 || s.CoversBytes != 30 || s.SearchIndexBytes != 22 || s.OtherBytes != 7 || s.DatabaseBytes == 0 {
		t.Errorf("storage: %+v", s)
	}
	if s.DiskTotalBytes == nil || *s.DiskFreeBytes > *s.DiskTotalBytes {
		t.Errorf("disk: %+v", s)
	}
	l := got.Library
	if l.Books != 1 || l.Files != 2 || l.Authors != 1 || l.Series != 1 || l.Highlights != 1 || l.ContentsFilled != 1 || l.ContentsUnchecked != 0 || l.SQLiteVersion == "" {
		t.Errorf("library: %+v", l)
	}
}

func TestModulesMarksTheDirectOnes(t *testing.T) {
	mod := "module x\n\nrequire (\n\tb.example/direct v1.0.0\n)\n\nrequire (\n\ta.example/other v2.0.0 // indirect\n)\n\nrequire c.example/single v0.1.0\n"
	got := modules([]*debug.Module{
		{Path: "a.example/other", Version: "v2.0.0"},
		{Path: "c.example/single", Version: "v0.1.0"},
		{Path: "b.example/direct", Version: "v1.0.0"},
	}, mod)
	want := []Module{{"b.example/direct", "v1.0.0", true}, {"c.example/single", "v0.1.0", true}, {"a.example/other", "v2.0.0", false}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", i, got[i], want[i])
		}
	}
}

// The computer's processors are those of /proc/stat, not only the ones this
// process may run on.
func TestCoresAreTheComputers(t *testing.T) {
	root := fstest.MapFS{"proc/stat": file("cpu  1 2 3 4 5\ncpu0 1\ncpu1 1\ncpu2 1\ncpufreq 1\n")}
	if n := cores(root); n != 3 {
		t.Errorf("%d", n)
	}
	if n := cores(fstest.MapFS{}); n != runtime.NumCPU() {
		t.Errorf("without /proc/stat: %d", n)
	}
}

func TestNoTemperatureFromAnUnknownSensor(t *testing.T) {
	if v := temperature(fstest.MapFS{"sys/class/thermal/thermal_zone0/type": file("acpitz"), "sys/class/thermal/thermal_zone0/temp": file("32000")}); v != nil {
		t.Errorf("%v", *v)
	}
}

func TestStorageOfALinkedDataFolder(t *testing.T) {
	c := collector(t, fstest.MapFS{})
	if err := os.WriteFile(filepath.Join(c.Paths.Books, "a.epub"), make([]byte, 1200), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(c.Paths.Root, link); err != nil {
		t.Fatal(err)
	}
	c.Paths = config.NewPaths(link)
	got, err := c.storage(context.Background())
	if err != nil || got.BooksBytes != 1200 || got.DatabaseBytes == 0 || got.Incomplete {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestStorageSaysWhenItCouldNotReadEverything(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	c := collector(t, fstest.MapFS{})
	closed := filepath.Join(c.Paths.Books, "closed")
	if err := os.Mkdir(closed, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(closed, 0o755) })
	got, err := c.storage(context.Background())
	if err != nil || !got.Incomplete {
		t.Errorf("%+v, %v", got, err)
	}
}

// Docker hides the device tree, where a Raspberry Pi has its name.
func TestModelInAContainer(t *testing.T) {
	root := fstest.MapFS{"proc/cpuinfo": file("processor\t: 0\nmodel name\t: ARMv8\n\nHardware\t: BCM2835\nModel\t\t: Raspberry Pi 4 Model B Rev 1.4\n")}
	if got := model(root); got != "Raspberry Pi 4 Model B Rev 1.4" {
		t.Errorf("model = %q", got)
	}
	if got := model(fstest.MapFS{}); got != "" {
		t.Errorf("model of nothing = %q", got)
	}
}

// The page's numbers come at once; only the processor is watched for a while.
func TestCollectDoesNotWaitForTheProcessor(t *testing.T) {
	c := collector(t, fstest.MapFS{})
	c.Sample = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := c.Collect(ctx); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := c.Processor(ctx); err == nil {
		t.Error("leaving did not stop the watching")
	}
}
