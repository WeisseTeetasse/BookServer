package kepub

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/epub"
	"bookserver/internal/events"
	"bookserver/internal/jobs"
	"bookserver/internal/store"
)

// KindKepubify is the job kind that converts books.
const KindKepubify = "kepubify"

// Service keeps every book's KEPUB current. It watches the library events:
// a book that was added or changed is checked, and if its KEPUB is missing
// or out of date (other EPUB, other metadata, other converter version) a
// kepubify job converts it. Nothing else has to call it.
type Service struct {
	Store   *store.Store
	Paths   config.Paths
	Jobs    *jobs.Manager
	Events  *events.Broker
	Library func(action string, ids []int64) // publishes library events

	mu      sync.Mutex
	pending map[int64]bool
	kick    chan struct{}

	// converting, if set, runs in a job after it loaded a stale book and
	// before it converts it. Tests use it to hold a job right there.
	converting func(ctx context.Context, r *jobs.Run, b *store.BookMeta)
}

// Kind is the job kind to register as KindKepubify. Conversions run one at
// a time (their own lane): two jobs converting the same book at once would
// write the same file, and the one finishing last would win even with older
// details, or a failing one could drop the other's good file (BS-08).
func (s *Service) Kind() jobs.Kind {
	return jobs.Kind{Title: "Convert for Kobo", Run: s.run, Lane: KindKepubify}
}

type jobParams struct {
	BookIDs []int64 `json:"bookIds"`
}

// MetadataOf is what goes into a book's KEPUB.
func MetadataOf(b *store.BookMeta) Metadata {
	md := Metadata{
		Title: b.Title, Series: b.Series, ISBN: b.ISBN, Description: b.Description,
		Language: b.Language, Publisher: b.Publisher, Date: b.PublishedDate,
	}
	if b.SeriesIndex.Valid {
		v := b.SeriesIndex.Float64
		md.SeriesIndex = &v
	}
	for _, a := range b.Authors {
		md.Authors = append(md.Authors, Author{Name: a.Name, FileAs: a.SortName})
	}
	return md
}

// MetaHash identifies the metadata written into a KEPUB.
func MetaHash(md Metadata) string {
	data, _ := json.Marshal(md)
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:16])
}

// Stale reports whether the book needs converting. A failed conversion is
// not retried until its EPUB, metadata or the converter changes.
func Stale(b *store.BookMeta) bool {
	epub, ok := b.Files["epub"]
	if !ok {
		return false
	}
	k := b.Kepub
	if k == nil || k.SourceSHA256 != epub.SHA256 || k.Converter != ConverterVersion || k.MetaHash != MetaHash(MetadataOf(b)) {
		return true
	}
	_, has := b.Files["kepub"]
	return !has && k.Error == ""
}

// Start checks the whole library once, then every book the library events
// name, until ctx ends.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	s.pending = map[int64]bool{}
	s.kick = make(chan struct{}, 1)
	s.mu.Unlock()

	go s.watch(ctx)
	go s.recordContents(ctx)
	if ids, err := s.Store.BookIDs(ctx); err == nil {
		s.Check(ids...)
	} else if ctx.Err() == nil {
		slog.Error("Could not list the books to check their KEPUBs", "code", "KEP-901", "err", err)
	}

	// Batch checks: an import publishes its books in small groups.
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.kick:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		s.mu.Lock()
		ids := make([]int64, 0, len(s.pending))
		for id := range s.pending {
			ids = append(ids, id)
		}
		s.pending = map[int64]bool{}
		s.mu.Unlock()
		if err := s.enqueueStale(ctx, ids); err != nil && ctx.Err() == nil {
			slog.Error("Could not check which books need a new KEPUB", "code", "KEP-902", "err", err)
		}
	}
}

// Check queues books for a staleness check.
func (s *Service) Check(ids ...int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		return
	}
	for _, id := range ids {
		s.pending[id] = true
	}
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// watch feeds library events into Check.
func (s *Service) watch(ctx context.Context) {
	for ctx.Err() == nil {
		_, _, ch, cancel := s.Events.Subscribe(0)
		func() {
			defer cancel()
			for {
				select {
				case <-ctx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return // fell behind: resubscribe and check everything
					}
					if ev.Name != "library" {
						continue
					}
					var le struct {
						Action  string  `json:"action"`
						BookIDs []int64 `json:"bookIds"`
					}
					if json.Unmarshal(ev.Data, &le) == nil && le.Action != "removed" {
						s.Check(le.BookIDs...)
					}
				}
			}
		}()
		if ctx.Err() == nil {
			if ids, err := s.Store.BookIDs(ctx); err == nil {
				s.Check(ids...)
			}
		}
	}
}

func (s *Service) enqueueStale(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	books, err := s.Store.LoadBookMeta(ctx, ids)
	if err != nil {
		return err
	}
	var stale []int64
	upgrades, name := 0, ""
	for _, b := range books {
		if Stale(b) {
			stale = append(stale, b.ID)
			name = b.Title
			if upgradable(b) {
				upgrades++
			}
		}
	}
	if len(stale) == 0 {
		return nil
	}
	title := fmt.Sprintf("Converting %d books for Kobo", len(stale))
	if len(stale) == 1 {
		title = "Converting " + name + " for Kobo"
	} else if upgrades == len(stale) {
		title = fmt.Sprintf("Checking the contents lists of %d books", len(stale))
	}
	_, err = s.Jobs.Enqueue(ctx, KindKepubify, title, jobParams{BookIDs: stale})
	return err
}

// ConvertAll queues every book whose KEPUB is out of date; with force, every
// book (for example after a kepubify fix the version check can't see).
func (s *Service) ConvertAll(ctx context.Context, force bool) error {
	if force {
		if _, err := s.Store.W.ExecContext(ctx, "UPDATE kepub_status SET converter = ''"); err != nil {
			return err
		}
	}
	ids, err := s.Store.BookIDs(ctx)
	if err != nil {
		return err
	}
	return s.enqueueStale(ctx, ids)
}

// run is the kepubify job. Safe to repeat: books already current are skipped.
func (s *Service) run(ctx context.Context, r *jobs.Run) (any, error) {
	var p jobParams
	if err := r.Decode(&p); err != nil {
		return nil, fmt.Errorf("bad params: %w", err)
	}
	type result struct {
		Converted int      `json:"converted"`
		Contents  int      `json:"contents"` // KEPUBs that only got a whole contents list
		Failed    []string `json:"failed"`
	}
	res := result{Failed: []string{}}
	var changed []int64
	flush := func() {
		if len(changed) > 0 && s.Library != nil {
			s.Library("updated", changed)
		}
		changed = nil
	}
	defer flush()
	last := time.Now()
	var unread error // the first file that could not be read

	for i, id := range p.BookIDs {
		if time.Since(last) > time.Second {
			flush()
			last = time.Now()
		}
		if err := ctx.Err(); err != nil {
			return res, err
		}
		books, err := s.Store.LoadBookMeta(ctx, []int64{id})
		if err != nil {
			return res, err
		}
		if len(books) == 0 || !Stale(books[0]) {
			continue
		}
		b := books[0]
		r.Progress(float64(i)/float64(len(p.BookIDs)), fmt.Sprintf("%d of %d: %s", i+1, len(p.BookIDs), b.Title))
		if s.converting != nil {
			s.converting(ctx, r, b)
		}
		if upgradable(b) {
			done, rewritten, err := s.upgrade(ctx, b)
			if errors.As(err, &epub.ReadError{}) {
				unread = cmp.Or(unread, err) // the other books can be fine
				res.Failed = append(res.Failed, b.Title)
				continue
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return res, err
			}
			if rewritten {
				res.Contents++
				changed = append(changed, b.ID)
			}
			if done {
				continue
			}
		}
		ok, rewritten, err := s.convert(ctx, b)
		if errors.Is(err, sql.ErrNoRows) {
			// The book disappeared or its EPUB changed during conversion.
			s.Check(b.ID)
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			if errors.As(err, &epub.ReadError{}) || errors.Is(err, errDamaged) {
				unread = cmp.Or(unread, err)
				res.Failed = append(res.Failed, b.Title)
				continue
			}
			return res, err
		}
		if ok {
			res.Converted++
		} else {
			res.Failed = append(res.Failed, b.Title)
		}
		if rewritten {
			changed = append(changed, b.ID)
		}
	}
	msg := fmt.Sprintf("%d converted", res.Converted)
	if res.Contents > 0 {
		msg += fmt.Sprintf(", %d contents lists filled in", res.Contents)
	}
	if len(res.Failed) > 0 {
		msg += fmt.Sprintf(", %d failed", len(res.Failed))
	}
	r.Progress(1, msg)
	return res, unread
}

// newKepubPath is where a book's new KEPUB goes: next to its EPUB, under a
// name the current KEPUB (inUse, "" if none) does not have. So the current
// file stays whole until the database names the new one, and is still there
// if that write fails. With just two names in turn, a file left behind by a
// crash is overwritten by the next conversion.
func newKepubPath(epub, inUse string) string {
	base := strings.TrimSuffix(epub, filepath.Ext(epub))
	if p := base + ".kepub.epub"; p != inUse {
		return p
	}
	return base + " (2).kepub.epub"
}

// errDamaged means that an EPUB is no longer the file that was imported.
var errDamaged = errors.New("the EPUB on disk is damaged")

// checkSource returns errDamaged when a book's EPUB is not the file the
// library knows, or can't be read to the end.
func (s *Service) checkSource(source store.MetaFile) error {
	d, err := describe(filepath.Join(s.Paths.Root, source.Path))
	if err != nil {
		return fmt.Errorf("%w: %w", errDamaged, err)
	}
	if d.SHA256 != source.SHA256 {
		return fmt.Errorf("%w: it is not the file that was imported", errDamaged)
	}
	return nil
}

// convert makes one book's KEPUB. ok is false when the book could not be
// converted (recorded on the book); an error is only for failures that are not
// the book's: a ReadError of this book's files, errDamaged, or one that should
// stop the job. rewritten is false when the KEPUB would be the same as the one in use,
// which then stays: another file makes the Kobo download the book again.
func (s *Service) convert(ctx context.Context, b *store.BookMeta) (ok, rewritten bool, err error) {
	source, current := b.Files["epub"], b.Files["kepub"]
	md := MetadataOf(b)
	st := store.KepubStatus{SourceSHA256: source.SHA256, MetaHash: MetaHash(md), Converter: ConverterVersion}
	rel := newKepubPath(source.Path, current.Path)
	dst := filepath.Join(s.Paths.Root, rel)
	now := time.Now().UTC()

	res, err := Convert(ctx, filepath.Join(s.Paths.Root, source.Path), dst, s.Paths.Tmp, md)
	if err != nil {
		if ctx.Err() != nil {
			return false, false, ctx.Err()
		}
		if passing(err) {
			return false, false, fmt.Errorf("could not make the KEPUB of %q: %w", b.Title, err) // the one in use stays
		}
		if current.Path != "" { // it can be the last good copy of the book
			if err := s.checkSource(source); err != nil {
				return false, false, fmt.Errorf("could not make the KEPUB of %q: %w", b.Title, err)
			}
		}
		slog.WarnContext(ctx, fmt.Sprintf("Could not convert %q to KEPUB for the Kobo", b.Title), "code", "KEP-210", "book", b.ID, "err", err)
		st.Error = err.Error()
		old, err := s.Store.SetKepubFailed(ctx, b.ID, st, now)
		if errors.Is(err, sql.ErrNoRows) {
			return false, false, err // source deleted or replaced
		}
		if err != nil {
			return false, false, err // nothing recorded: the KEPUB is still in use
		}
		if old != "" {
			os.Remove(filepath.Join(s.Paths.Root, old))
		}
		return false, true, nil
	}
	if current.Path != "" { // a good EPUB of another book must not take its place
		if err := s.checkSource(source); err != nil {
			os.Remove(dst)
			return false, false, fmt.Errorf("could not make the KEPUB of %q: %w", b.Title, err)
		}
	}
	file := store.MetaFile{Path: rel, Size: res.Size, SHA256: res.SHA256}
	rewritten = !s.isSame(current, dst)
	if !rewritten {
		os.Remove(dst)
		file = current
	}
	st.ContentsFilled = sql.NullBool{Bool: res.Contents != nil, Valid: true}
	old, err := s.Store.SetKepub(ctx, b.ID, file, st, now)
	if err != nil {
		if rewritten {
			os.Remove(dst) // never the file the library names, see newKepubPath
		}
		return false, false, err
	}
	if old != "" {
		os.Remove(filepath.Join(s.Paths.Root, old))
	}
	slog.DebugContext(ctx, fmt.Sprintf("Made the KEPUB of %q (%d KB).", b.Title, res.Size/1024), "code", "KEP-110", "book", b.ID)
	if rewritten {
		logContents(ctx, b, res.Contents, res.ContentsErr)
	}
	return true, rewritten, nil
}

// isSame reports whether the KEPUB in use has the same files in it as a new
// one. The zips themselves always differ, by their times. One that can't be
// read is not the same: the new one is good, and converting anew is how to get
// rid of a file on a bad spot of the disk.
func (s *Service) isSame(current store.MetaFile, name string) bool {
	if current.Path == "" {
		return false
	}
	inUse := filepath.Join(s.Paths.Root, current.Path)
	if d, err := describe(inUse); err != nil || d.SHA256 != current.SHA256 {
		return false
	}
	a, err := zip.OpenReader(inUse)
	if err != nil {
		return false
	}
	defer a.Close()
	b, err := zip.OpenReader(name)
	if err != nil {
		return false
	}
	defer b.Close()
	return sameFiles(a.File, b.File)
}

func sameFiles(a, b []*zip.File) bool {
	byName := func(x, y *zip.File) int { return cmp.Compare(x.Name, y.Name) }
	a, b = slices.SortedStableFunc(slices.Values(a), byName), slices.SortedStableFunc(slices.Values(b), byName)
	if !slices.EqualFunc(a, b, func(x, y *zip.File) bool {
		return x.Name == y.Name && x.CRC32 == y.CRC32 && x.UncompressedSize64 == y.UncompressedSize64
	}) {
		return false
	}
	bufA, bufB := make([]byte, 32<<10), make([]byte, 32<<10)
	return slices.EqualFunc(a, b, func(x, y *zip.File) bool { return sameContent(x, y, bufA, bufB) })
}

func sameContent(x, y *zip.File, bufA, bufB []byte) bool {
	a, err := x.Open()
	if err != nil {
		return false
	}
	defer a.Close()
	b, err := y.Open()
	if err != nil {
		return false
	}
	defer b.Close()
	for {
		n, errA := io.ReadFull(a, bufA)
		m, errB := io.ReadFull(b, bufB)
		if !bytes.Equal(bufA[:n], bufB[:m]) || errA != errB {
			return false
		}
		if errA != nil {
			return errA == io.EOF || errA == io.ErrUnexpectedEOF // else a bad checksum
		}
	}
}

// upgradable reports whether the book's KEPUB is current but for its
// contents list.
func upgradable(b *store.BookMeta) bool {
	k := b.Kepub
	_, has := b.Files["kepub"]
	return has && k != nil && k.Error == "" && k.Converter != ConverterVersion && strings.HasPrefix(k.Converter, sameFamily) &&
		k.SourceSHA256 == b.Files["epub"].SHA256 && k.MetaHash == MetaHash(MetadataOf(b))
}

// upgrade brings such a KEPUB up to date. Converting it again would give
// another file, and the Kobo would download every book of the library anew;
// so one with a fine list stays the very same file, and only the others are
// written with a new list. done is false when the book needs a conversion
// after all: its KEPUB is gone, or its list is not the EPUB's, because an
// earlier version wrote another one into it or the conversion spoiled it (withNCXType).
// An error is as in convert.
func (s *Service) upgrade(ctx context.Context, b *store.BookMeta) (done, rewritten bool, err error) {
	file := b.Files["kepub"]
	src := filepath.Join(s.Paths.Root, file.Path)
	if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	same, err := sameContents(src, filepath.Join(s.Paths.Root, b.Files["epub"].Path))
	if err != nil {
		return false, false, fmt.Errorf("could not check the KEPUB of %q: %w", b.Title, err)
	}
	if !same {
		return false, false, nil
	}
	rel := newKepubPath(b.Files["epub"].Path, file.Path)
	dst := filepath.Join(s.Paths.Root, rel)
	change, contentsErr := FillContents(src, dst, s.Paths.Tmp)
	if passing(contentsErr) {
		return false, false, fmt.Errorf("could not make the KEPUB of %q: %w", b.Title, contentsErr) // tried again
	}
	if change != nil {
		res, err := describe(dst)
		if err != nil {
			os.Remove(dst)
			return false, false, err
		}
		file = store.MetaFile{Path: rel, Size: res.Size, SHA256: res.SHA256}
	}
	st := *b.Kepub
	st.Converter = ConverterVersion
	st.ContentsFilled = sql.NullBool{Bool: change != nil, Valid: true}
	old, err := s.Store.SetKepub(ctx, b.ID, file, st, time.Now().UTC())
	if err != nil {
		if change != nil {
			os.Remove(dst) // never the file the library names, see newKepubPath
		}
		return false, false, err
	}
	if old != "" {
		os.Remove(filepath.Join(s.Paths.Root, old))
	}
	logContents(ctx, b, change, contentsErr)
	return true, change != nil, nil
}

// sameContents reports whether a KEPUB still has the contents list of its
// EPUB. A broken KEPUB does not; a broken EPUB could give no better one. An
// error is a ReadError.
func sameContents(kepub, source string) (bool, error) {
	list := func(name string) (list []epub.ContentsEntry, broken bool, err error) {
		b, err := epub.Open(name)
		if errors.As(err, &epub.ReadError{}) {
			return nil, true, err
		}
		if err != nil {
			return nil, true, nil
		}
		defer b.Close()
		list = b.ListedContents()
		return list, false, b.ReadErr()
	}
	want, broken, err := list(source)
	if err != nil || broken {
		return broken, err
	}
	got, broken, err := list(kepub)
	return !broken && slices.Equal(got, want), err
}

func logContents(ctx context.Context, b *store.BookMeta, change *ContentsChange, err error) {
	if err != nil {
		slog.WarnContext(ctx, fmt.Sprintf("Could not check the contents list of %q; it stays as it is", b.Title), "code", "KEP-211", "book", b.ID, "err", err)
	} else if change != nil {
		slog.InfoContext(ctx, fmt.Sprintf("The contents list of %q left out chapters: it had %d lines and now has %d.", b.Title, change.Before, change.After), "code", "KEP-111", "book", b.ID)
	}
}

// Summary counts the library's books by KEPUB state.
type Summary struct {
	Books, Ready, Pending int
	Failed                []Failure
}

type Failure struct {
	BookID int64
	Title  string
	Error  string
}

func (s *Service) Summary(ctx context.Context) (Summary, error) {
	out := Summary{Failed: []Failure{}}
	ids, err := s.Store.BookIDs(ctx)
	if err != nil {
		return out, err
	}
	books, err := s.Store.LoadBookMeta(ctx, ids)
	if err != nil {
		return out, err
	}
	for _, b := range books {
		if _, ok := b.Files["epub"]; !ok {
			continue
		}
		out.Books++
		_, has := b.Files["kepub"]
		switch {
		case Stale(b):
			out.Pending++
		case b.Kepub != nil && b.Kepub.Error != "":
			out.Failed = append(out.Failed, Failure{BookID: b.ID, Title: b.Title, Error: b.Kepub.Error})
		case has:
			out.Ready++
		default:
			out.Pending++
		}
	}
	return out, nil
}
