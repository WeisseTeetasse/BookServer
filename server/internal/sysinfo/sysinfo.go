// Package sysinfo measures the server and the computer it runs on, once,
// when somebody asks (GET /system/info).
//
// The computer's numbers come from /proc and /sys. They are the whole
// computer's also inside a Docker container, which is why they are kept
// apart from the server process's own. A number that cannot be read (on a
// Mac, or hidden from the container) is left nil, never guessed.
package sysinfo

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	buildinfo "bookserver"
	"bookserver/internal/config"
	"bookserver/internal/store"
)

// Info is one measurement.
type Info struct {
	App       App
	Machine   Machine
	Storage   Storage
	Library   Library
	Libraries []Module // sorted: direct ones first, then by name
}

type App struct {
	Version   string // the release, e.g. "1.0"
	Build     string // the commit it was built from, "" if not known
	GoVersion string
	Platform  string // e.g. "linux/arm64"
	Container bool   // running inside a Docker container
	StartedAt time.Time
	Uptime    time.Duration

	MemoryBytes     *int64        // memory the process holds now
	PeakMemoryBytes *int64        // the most it has held since start
	CPUTime         time.Duration // processor time used since start
}

type Machine struct {
	Model                string    // e.g. "Raspberry Pi 4 Model B Rev 1.4", "" if unknown
	Cores                int       // of the computer, also those this process may not use
	Load                 []float64 // 1, 5 and 15 minutes
	MemoryTotalBytes     *int64
	MemoryAvailableBytes *int64
	TemperatureC         *float64
	Uptime               *time.Duration
}

type Storage struct {
	DatabaseBytes    int64 // with its -wal and -shm
	SearchIndexBytes int64
	BooksBytes       int64
	CoversBytes      int64
	OtherBytes       int64 // everything else in the data folder
	DiskTotalBytes   *int64
	DiskFreeBytes    *int64
	Incomplete       bool // some files could not be read, so the sizes are too small
}

type Library struct {
	Books         int64
	Files         int64
	Authors       int64
	Series        int64
	Highlights    int64 // highlights and notes, without bookmarks and the trash
	SQLiteVersion string

	ContentsFilled    int64 // books whose chapter list BookServer filled in
	ContentsUnchecked int64 // KEPUBs not yet looked at for that
}

// Module is a Go library the server is built from.
type Module struct {
	Name    string
	Version string
	Direct  bool // the server asks for it itself, not only through another one
}

// Collector measures. The zero value of the optional fields means the real
// system.
type Collector struct {
	Store     *store.Store
	Paths     config.Paths
	Build     string // the commit, "" if not known
	StartedAt time.Time

	Root   fs.FS         // optional: the file system /proc and /sys are read from
	Sample time.Duration // optional: how long processor use is watched
}

func (c *Collector) root() fs.FS {
	if c.Root != nil {
		return c.Root
	}
	return os.DirFS("/")
}

// Collect takes one measurement, without waiting for anything: processor use
// has to be watched for a while and is Processor's.
func (c *Collector) Collect(ctx context.Context) (Info, error) {
	root := c.root()
	info := Info{
		App: App{
			Version: buildinfo.Release, Build: c.Build, GoVersion: strings.TrimPrefix(runtime.Version(), "go"),
			Platform: runtime.GOOS + "/" + runtime.GOARCH, Container: exists(root, ".dockerenv"),
			StartedAt: c.StartedAt, Uptime: time.Since(c.StartedAt), CPUTime: cpuTime(),
		},
		Machine: Machine{Cores: cores(root), Model: model(root)},
	}

	status := fields(root, "proc/self/status")
	info.App.MemoryBytes = kilobytes(status, "VmRSS")
	info.App.PeakMemoryBytes = kilobytes(status, "VmHWM")
	mem := fields(root, "proc/meminfo")
	info.Machine.MemoryTotalBytes = kilobytes(mem, "MemTotal")
	info.Machine.MemoryAvailableBytes = kilobytes(mem, "MemAvailable")
	info.Machine.Load = load(root)
	info.Machine.TemperatureC = temperature(root)
	info.Machine.Uptime = uptime(root)

	storage, err := c.storage(ctx)
	if err != nil {
		return Info{}, err
	}
	info.Storage = storage
	if info.Library, err = c.library(ctx); err != nil {
		return Info{}, err
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		info.Libraries = modules(bi.Deps, buildinfo.GoMod)
	}
	return info, nil
}

// Processor is how busy the processors were while they were watched, as
// shares of all of them.
type Processor struct {
	AppPercent     *float64 // the server process alone
	MachinePercent *float64 // the whole computer
}

const sample = 500 * time.Millisecond

// Processor watches for half a second.
func (c *Collector) Processor(ctx context.Context) (Processor, error) {
	root := c.root()
	wait := c.Sample
	if wait == 0 {
		wait = sample
	}
	busy0, all0, ok0 := cpuTicks(root)
	self0, start := cpuTime(), time.Now()
	select {
	case <-ctx.Done():
		return Processor{}, ctx.Err()
	case <-time.After(wait):
	}
	self1, elapsed := cpuTime(), time.Since(start)
	busy1, all1, ok1 := cpuTicks(root)

	var p Processor
	p.AppPercent = percent(float64(self1-self0), float64(elapsed)*float64(cores(root)))
	if ok0 && ok1 {
		p.MachinePercent = percent(float64(busy1-busy0), float64(all1-all0))
	}
	return p, nil
}

func (c *Collector) library(ctx context.Context) (Library, error) {
	var l Library
	err := c.Store.R.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM books),
		(SELECT count(*) FROM book_files),
		(SELECT count(*) FROM authors),
		(SELECT count(*) FROM series),
		(SELECT count(*) FROM annotations WHERE deleted_at IS NULL AND kind <> 'bookmark'),
		sqlite_version(),
		(SELECT count(*) FROM kepub_status k JOIN book_files f ON f.book_id = k.book_id AND f.format = 'kepub'
			WHERE k.contents_filled = 1 AND k.error IS NULL),
		(SELECT count(*) FROM kepub_status k JOIN book_files f ON f.book_id = k.book_id AND f.format = 'kepub'
			WHERE k.contents_filled IS NULL AND k.error IS NULL)`).Scan(&l.Books, &l.Files, &l.Authors, &l.Series, &l.Highlights,
		&l.SQLiteVersion, &l.ContentsFilled, &l.ContentsUnchecked)
	return l, err
}

func (c *Collector) storage(ctx context.Context) (Storage, error) {
	var s Storage
	// The data folder may be a link; a walk does not follow one it starts on.
	dir, err := filepath.EvalSymlinks(c.Paths.Root)
	if err != nil {
		return Storage{}, err
	}
	paths := config.NewPaths(dir)
	// A scratch file that is gone meanwhile is no gap in the sizes.
	missed := func(err error) {
		if !errors.Is(err, fs.ErrNotExist) {
			s.Incomplete = true
		}
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			missed(err)
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			missed(err)
			return nil
		}
		size := fi.Size()
		switch {
		case isDatabase(path, paths.DB):
			s.DatabaseBytes += size
		case isDatabase(path, paths.ContentDB):
			s.SearchIndexBytes += size
		case within(path, paths.Books):
			s.BooksBytes += size
		case within(path, paths.Covers):
			s.CoversBytes += size
		default:
			s.OtherBytes += size
		}
		return nil
	})
	if err != nil {
		return Storage{}, err
	}
	var st syscall.Statfs_t
	if syscall.Statfs(c.Paths.Root, &st) == nil {
		total, free := int64(st.Blocks)*int64(st.Bsize), int64(st.Bavail)*int64(st.Bsize)
		s.DiskTotalBytes, s.DiskFreeBytes = &total, &free
	}
	return s, nil
}

func isDatabase(path, db string) bool {
	return path == db || path == db+"-wal" || path == db+"-shm"
}

func within(path, dir string) bool {
	return strings.HasPrefix(path, dir+string(filepath.Separator))
}

func modules(deps []*debug.Module, mod string) []Module {
	direct := map[string]bool{}
	for _, line := range strings.Split(mod, "\n") {
		f := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "require "))
		if len(f) >= 2 && strings.HasPrefix(f[1], "v") && !strings.Contains(line, "// indirect") {
			direct[f[0]] = true
		}
	}
	out := make([]Module, 0, len(deps))
	for _, d := range deps {
		v := d.Version
		if d.Replace != nil {
			v = d.Replace.Version
		}
		out = append(out, Module{Name: d.Path, Version: v, Direct: direct[d.Path]})
	}
	slices.SortFunc(out, func(a, b Module) int {
		if a.Direct != b.Direct {
			if a.Direct {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// cpuTime is the processor time this process has used since it started.
func cpuTime() time.Duration {
	var u syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &u) != nil {
		return 0
	}
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

func percent(part, whole float64) *float64 {
	if whole <= 0 {
		return nil
	}
	p := min(100, max(0, 100*part/whole))
	return &p
}

func exists(root fs.FS, name string) bool {
	_, err := fs.Stat(root, name)
	return err == nil
}

func text(root fs.FS, name string) string {
	b, err := fs.ReadFile(root, name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.Trim(string(b), "\x00\n"))
}

// model is what the computer calls itself. Docker hides the device tree; a
// Raspberry Pi says it in /proc/cpuinfo too.
func model(root fs.FS) string {
	if m := text(root, "proc/device-tree/model"); m != "" {
		return m
	}
	for _, line := range strings.Split(text(root, "proc/cpuinfo"), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "Model" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// cores counts the computer's processors in /proc/stat, which the whole
// computer's share is of. runtime.NumCPU is only what this process may use.
func cores(root fs.FS) int {
	n := 0
	for _, line := range strings.Split(text(root, "proc/stat"), "\n") {
		if rest, ok := strings.CutPrefix(line, "cpu"); ok && rest != "" && rest[0] >= '0' && rest[0] <= '9' {
			n++
		}
	}
	if n == 0 {
		return runtime.NumCPU()
	}
	return n
}

// cpuTicks reads the first line of /proc/stat: the time all cores spent
// working and the time there was in total, in clock ticks.
func cpuTicks(root fs.FS) (busy, all uint64, ok bool) {
	line, _, _ := strings.Cut(text(root, "proc/stat"), "\n")
	f := strings.Fields(line)
	if len(f) < 6 || f[0] != "cpu" {
		return 0, 0, false
	}
	// user nice system idle iowait irq softirq steal; guest time is
	// already in user and nice.
	for i, s := range f[1:min(len(f), 9)] {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return 0, 0, false
		}
		all += n
		if i != 3 && i != 4 { // idle, iowait
			busy += n
		}
	}
	return busy, all, true
}

// fields reads "Name: value" lines, as in /proc/meminfo.
func fields(root fs.FS, name string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text(root, name), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}

func kilobytes(f map[string]string, name string) *int64 {
	s, ok := strings.CutSuffix(f[name], " kB")
	if !ok {
		return nil
	}
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return nil
	}
	n *= 1024
	return &n
}

func load(root fs.FS) []float64 {
	f := strings.Fields(text(root, "proc/loadavg"))
	if len(f) < 3 {
		return nil
	}
	out := make([]float64, 3)
	for i := range out {
		n, err := strconv.ParseFloat(f[i], 64)
		if err != nil {
			return nil
		}
		out[i] = n
	}
	return out
}

// temperature is the processor's, in degrees: of the thermal zone that says
// it is one. A computer's first zone can be anything.
func temperature(root fs.FS) *float64 {
	zones, _ := fs.Glob(root, "sys/class/thermal/thermal_zone*")
	for _, zone := range zones {
		kind := strings.ToLower(text(root, zone+"/type"))
		if !strings.Contains(kind, "cpu") && kind != "x86_pkg_temp" {
			continue
		}
		if n, err := strconv.ParseFloat(text(root, zone+"/temp"), 64); err == nil {
			n /= 1000
			return &n
		}
	}
	return nil
}

func uptime(root fs.FS) *time.Duration {
	f := strings.Fields(text(root, "proc/uptime"))
	if len(f) == 0 {
		return nil
	}
	n, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return nil
	}
	d := time.Duration(n * float64(time.Second))
	return &d
}
