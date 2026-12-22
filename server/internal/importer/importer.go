// Package importer adds EPUB files to the library.
//
// An upload is staged first (Stage: files streamed to the incoming folder,
// hashed on the way), then one "import" job reads them (Run): metadata,
// cover and thumbnail, duplicate checks, then the book is filed under
// books/<uuid>/ and written to the database. The job is safe to run again
// after an interruption: books this upload already added are recognised by
// their UUID (see Batch.bookUUID) and reported as imported, not as duplicates.
package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"bookserver/internal/config"
	"bookserver/internal/covers"
	"bookserver/internal/epub"
	"bookserver/internal/htmlclean"
	"bookserver/internal/isbnscan"
	"bookserver/internal/jobs"
	"bookserver/internal/kepub"
	"bookserver/internal/review"
	"bookserver/internal/store"
	"bookserver/internal/store/dbq"
)

// Job kinds registered by this package.
const (
	KindImport     = "import"
	KindThumbnails = "thumbnails"
)

// Duplicate handling (the upload's `duplicates` parameter): a book that
// looks like one already in the library is imported and queued for review,
// or just imported. An identical file is always skipped.
const (
	DuplicatesReview = "review"
	DuplicatesAdd    = "add"
)

// KindDuplicate is the review item kind for suspected duplicates.
const KindDuplicate = "duplicate"

// Reasons a file counts as a duplicate.
const (
	ReasonSameFile        = "sameFile"
	ReasonSameISBN        = "sameIsbn"
	ReasonSameTitleAuthor = "sameTitleAuthor"
)

type Importer struct {
	Store *store.Store
	Paths config.Paths
	// Library is told about added books (ids), batched; it publishes the
	// `library` event.
	Library func(action string, ids []int64)
	// Review receives suspected duplicates.
	Review         *review.Queue
	EditionChanged func(int64)
	RemovalQueued  func()
	// MaxFileSize replaces the package's limit for one uploaded file (tests
	// set a small one); 0 keeps it.
	MaxFileSize int64

	// commit serialises the final duplicate check and insert, so two
	// uploads of the same book running at once cannot both get in.
	commit sync.Mutex
}

// Batch is one upload: its files wait in incoming/<ID>/, described by
// incoming/<ID>/manifest.json, until the import job has read them.
type Batch struct {
	ID         string       `json:"id"`
	Duplicates string       `json:"duplicates"`
	StagedAt   time.Time    `json:"stagedAt"`
	Files      []StagedFile `json:"files"`
	Rejected   []Failure    `json:"rejected"`
}

// JobParams are an import job's params. They stay small on purpose: job
// params travel with every progress event, the file list does not.
type JobParams struct {
	Batch      string `json:"batch"`
	Files      int    `json:"files"`
	Duplicates string `json:"duplicates"`
}

func (b Batch) JobParams() JobParams {
	return JobParams{Batch: b.ID, Files: len(b.Files) + len(b.Rejected), Duplicates: b.Duplicates}
}

// bookUUID is the UUID of the book this batch makes from f. It depends only
// on the batch and the file's content, so a batch that runs again recognises
// the books it already added, and no other upload can claim them.
func (b Batch) bookUUID(f StagedFile) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("bookserver:import:"+b.ID+":"+f.SHA256)).String()
}

type StagedFile struct {
	Name   string `json:"name"` // as uploaded
	Path   string `json:"path"` // inside the incoming folder
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Result is an import job's result (ImportResult in the API).
type Result struct {
	Imported   []Imported  `json:"imported"`
	Duplicates []Duplicate `json:"duplicates"`
	Failed     []Failure   `json:"failed"`
}

type Imported struct {
	File         string `json:"file"`
	BookID       int64  `json:"bookId"`
	Title        string `json:"title"`
	DuplicateOf  int64  `json:"duplicateOf,omitempty"`
	ReviewItemID int64  `json:"reviewItemId,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

type Duplicate struct {
	File   string `json:"file"`
	BookID int64  `json:"bookId"`
	Reason string `json:"reason"`
}

type Failure struct {
	File  string `json:"file"`
	Error string `json:"error"`
}

// JobTitle is the title shown in a job tray for an upload.
func JobTitle(p Batch) string {
	n := len(p.Files) + len(p.Rejected)
	if n == 1 {
		name := ""
		if len(p.Files) == 1 {
			name = p.Files[0].Name
		} else {
			name = p.Rejected[0].File
		}
		return "Importing " + bookName(name)
	}
	return fmt.Sprintf("Importing %d books", n)
}

// ImportKind is the job kind to register for imports.
// The batch folder is removed only once the job is saved as done, so a stop
// in between never queues an import whose files are gone.
func (im *Importer) ImportKind() jobs.Kind {
	return jobs.Kind{Title: "Import", Run: im.Run, AfterDone: im.afterImport}
}

func (im *Importer) afterImport(params json.RawMessage) {
	var jp JobParams
	if json.Unmarshal(params, &jp) == nil && jp.Batch != "" {
		im.Unstage(Batch{ID: jp.Batch})
	}
}

// Run is the import job.
func (im *Importer) Run(ctx context.Context, r *jobs.Run) (any, error) {
	var jp JobParams
	if err := r.Decode(&jp); err != nil {
		return nil, fmt.Errorf("bad params: %w", err)
	}
	p, err := im.loadBatch(jp.Batch)
	if err != nil {
		return nil, fmt.Errorf("the uploaded files are gone: %w", err)
	}
	res := &Result{Imported: []Imported{}, Duplicates: []Duplicate{}, Failed: append([]Failure{}, p.Rejected...)}

	var added []int64
	lastFlush := time.Now()
	flush := func() {
		if len(added) > 0 && im.Library != nil {
			im.Library("added", added)
		}
		added, lastFlush = nil, time.Now()
	}
	defer flush()

	// The same file twice in one upload: the second copy is a duplicate of
	// whatever the first became.
	bySHA := map[string]int64{}

	for _, f := range p.Rejected {
		slog.WarnContext(ctx, fmt.Sprintf("Did not import %q: %s", f.File, f.Error), "code", "IMP-201")
	}
	n := len(p.Files)
	for i, f := range p.Files {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		r.Progress(float64(i)/float64(max(n, 1)), fmt.Sprintf("%d of %d: %s", i+1, n, f.Name))
		if prev, ok := bySHA[f.SHA256]; ok {
			os.Remove(im.incomingPath(p, f))
			nDup, nFail := len(res.Duplicates), len(res.Failed)
			if prev != 0 {
				res.Duplicates = append(res.Duplicates, Duplicate{File: f.Name, BookID: prev, Reason: ReasonSameFile})
			} else {
				res.Failed = append(res.Failed, Failure{File: f.Name, Error: "same file as one that failed above"})
			}
			logOutcome(ctx, res, len(res.Imported), nDup, nFail)
			continue
		}
		nImp, nDup, nFail := len(res.Imported), len(res.Duplicates), len(res.Failed)
		id, err := im.importOne(ctx, p, f, res)
		logOutcome(ctx, res, nImp, nDup, nFail)
		switch {
		case len(res.Imported) > nImp:
			bySHA[f.SHA256] = res.Imported[nImp].BookID
		case len(res.Duplicates) > nDup && res.Duplicates[nDup].Reason == ReasonSameFile:
			bySHA[f.SHA256] = res.Duplicates[nDup].BookID
		default:
			bySHA[f.SHA256] = 0
		}
		if err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			// Only the database failing ends the job; a bad file does not.
			return res, err
		}
		if id != 0 {
			added = append(added, id)
		}
		if time.Since(lastFlush) > 500*time.Millisecond {
			flush()
		}
	}
	r.Progress(1, summary(res))
	return res, nil // the batch folder goes in afterImport
}

// reasonText says in words why a file counts as a duplicate.
func reasonText(reason string) string {
	switch reason {
	case ReasonSameFile:
		return "the same file"
	case ReasonSameISBN:
		return "the same ISBN"
	case ReasonSameTitleAuthor:
		return "the same title and author"
	}
	return reason
}

// logOutcome writes one line for what happened to one file: whatever was
// added to res since the counts were taken.
func logOutcome(ctx context.Context, res *Result, nImp, nDup, nFail int) {
	for _, i := range res.Imported[nImp:] {
		if i.DuplicateOf != 0 {
			slog.InfoContext(ctx, fmt.Sprintf("Imported %q from %q. It may be a duplicate of book %d (%s), so it is waiting on the review page.",
				i.Title, i.File, i.DuplicateOf, reasonText(i.Reason)), "code", "IMP-120", "book", i.BookID, "duplicateOf", i.DuplicateOf)
		} else {
			slog.InfoContext(ctx, fmt.Sprintf("Imported %q from %q.", i.Title, i.File), "code", "IMP-110", "book", i.BookID)
		}
	}
	for _, d := range res.Duplicates[nDup:] {
		slog.InfoContext(ctx, fmt.Sprintf("Skipped %q: the library already has %s (book %d).", d.File, reasonText(d.Reason), d.BookID),
			"code", "IMP-130", "book", d.BookID)
	}
	for _, f := range res.Failed[nFail:] {
		slog.WarnContext(ctx, fmt.Sprintf("Could not import %q: %s", f.File, f.Error), "code", "IMP-210")
	}
}

func countReview(r *Result) int {
	n := 0
	for _, i := range r.Imported {
		if i.ReviewItemID != 0 {
			n++
		}
	}
	return n
}

func summary(r *Result) string {
	parts := []string{fmt.Sprintf("%d imported", len(r.Imported))}
	if len(r.Duplicates) > 0 {
		parts = append(parts, fmt.Sprintf("%d already in the library", len(r.Duplicates)))
	}
	if n := countReview(r); n > 0 {
		parts = append(parts, fmt.Sprintf("%d to review", n))
	}
	if len(r.Failed) > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", len(r.Failed)))
	}
	return strings.Join(parts, ", ")
}

// importOne imports a staged file and records the outcome in res. It
// returns the new book's id (0 when none was added) and an error only for
// failures that should stop the whole job.
func (im *Importer) importOne(ctx context.Context, p Batch, f StagedFile, res *Result) (int64, error) {
	src := im.incomingPath(p, f)
	fail := func(msg string) (int64, error) {
		os.Remove(src)
		res.Failed = append(res.Failed, Failure{File: f.Name, Error: msg})
		return 0, nil
	}

	// Identical file already in the library? If the book carries the UUID
	// this batch gives it, an earlier run of this very job added it.
	bookUUID := p.bookUUID(f)
	prev, err := im.Store.RQ.FindBookBySHA256(ctx, f.SHA256)
	switch {
	case err == nil:
		os.Remove(src)
		if prev.Uuid == bookUUID {
			res.Imported = append(res.Imported, Imported{File: f.Name, BookID: prev.ID, Title: prev.Title})
		} else {
			res.Duplicates = append(res.Duplicates, Duplicate{File: f.Name, BookID: prev.ID, Reason: ReasonSameFile})
		}
		return 0, nil
	case !errors.Is(err, sql.ErrNoRows):
		return 0, err
	}
	if _, err := os.Stat(src); err != nil {
		return fail("the uploaded file is gone (upload interrupted?)")
	}

	book, err := epub.Open(src)
	if err != nil {
		return fail(readableEPUBError(err))
	}
	defer book.Close()
	// Every book goes to the Kobo, so one that kepubify cannot convert is
	// refused (owner, 2026-12-18).
	if err := kepub.Check(ctx, src); err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return fail("broken EPUB, it can't be converted for the Kobo: " + strings.TrimPrefix(err.Error(), "read source EPUB: "))
	}
	md := cleanMetadata(book.Metadata, f.Name)
	if md.ISBN == "" {
		// No ISBN in the metadata: take the one printed on the copyright
		// page (ebook edition first), if the book has one.
		if isbns, err := isbnscan.Scan(src); err == nil && len(isbns) > 0 {
			md.ISBN = isbns[0]
		}
	}

	var cover covers.Result
	hasCover := false
	if book.HasCover() {
		if data, _, err := book.Cover(); err == nil {
			if cover, err = covers.Save(im.Paths, bookUUID, data); err == nil {
				hasCover = true
			} else {
				slog.WarnContext(ctx, fmt.Sprintf("The cover in %q could not be used; the book is imported without one", f.Name), "code", "IMP-220", "err", err)
			}
		}
	}
	im.commit.Lock()
	defer im.commit.Unlock()

	// Check again under the lock: a job running alongside may just have
	// added the same book.
	if prev, err := im.Store.RQ.FindBookBySHA256(ctx, f.SHA256); err == nil {
		covers.Remove(im.Paths, bookUUID)
		os.Remove(src)
		res.Duplicates = append(res.Duplicates, Duplicate{File: f.Name, BookID: prev.ID, Reason: ReasonSameFile})
		return 0, nil
	}
	// A book that only looks like one already there is imported and
	// queued for review (unless the upload said to just add it).
	var dupOf int64
	var dupReason string
	if p.Duplicates != DuplicatesAdd {
		if dupOf, dupReason, err = im.findDuplicate(ctx, md); err != nil {
			covers.Remove(im.Paths, bookUUID)
			return 0, err
		}
	}

	// File the book: books/<uuid>/<title>.epub (relative path in the DB).
	rel := filepath.Join("books", bookUUID, fileName(md.Title)+".epub")
	dst := filepath.Join(im.Paths.Root, rel)
	if err := placeFile(src, dst); err != nil {
		covers.Remove(im.Paths, bookUUID)
		return 0, fmt.Errorf("storing %s: %w", f.Name, err)
	}
	undo := func() {
		os.RemoveAll(filepath.Dir(dst))
		covers.Remove(im.Paths, bookUUID)
	}

	id, itemID, err := im.insert(ctx, bookUUID, md, hasCover, cover.Color, f, rel, dupOf, dupReason, p.Duplicates == DuplicatesAdd)
	if err != nil {
		undo()
		return 0, err
	}
	os.Remove(src)
	imp := Imported{File: f.Name, BookID: id, Title: md.Title}
	if itemID != 0 {
		imp.DuplicateOf, imp.ReviewItemID, imp.Reason = dupOf, itemID, dupReason
		if im.Review != nil {
			im.Review.Added(itemID)
		}
	}
	res.Imported = append(res.Imported, imp)
	return id, nil
}

func (im *Importer) findDuplicate(ctx context.Context, md epub.Metadata) (int64, string, error) {
	if md.ISBN != "" {
		id, err := im.Store.RQ.FindBookByISBN(ctx, sql.NullString{String: md.ISBN, Valid: true})
		if err == nil {
			return id, ReasonSameISBN, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, "", err
		}
	}
	if len(md.Authors) > 0 {
		return im.normalizedMatch(ctx, md)
	}
	return 0, "", nil
}

// insert writes the book, and its review item when it looks like dupOf,
// in one transaction.
func (im *Importer) insert(ctx context.Context, bookUUID string, md epub.Metadata, hasCover bool, color string, f StagedFile, rel string, dupOf int64, dupReason string, skip bool) (int64, int64, error) {
	now := time.Now().UTC()
	var id, itemID int64
	err := im.Store.InTx(ctx, func(q *dbq.Queries, tx *sql.Tx) error {
		var seriesID sql.NullInt64
		if md.Series != "" {
			sid, err := q.UpsertSeries(ctx, dbq.UpsertSeriesParams{Name: md.Series, SortName: SortTitle(md.Series, md.Language)})
			if err != nil {
				return err
			}
			seriesID = sql.NullInt64{Int64: sid, Valid: true}
		}
		sortTitle := md.SortTitle
		if sortTitle == "" {
			sortTitle = SortTitle(md.Title, md.Language)
		}
		coverVersion := int64(0)
		if hasCover {
			coverVersion = 1
		}
		var err error
		id, err = q.InsertBook(ctx, dbq.InsertBookParams{
			Uuid: bookUUID, Title: md.Title, SortTitle: sortTitle,
			Subtitle: nullStr(md.Subtitle), Description: nullStr(md.Description),
			Language: nullStr(md.Language), Publisher: nullStr(md.Publisher),
			PublishedDate: nullStr(md.Date), Isbn: nullStr(md.ISBN),
			SeriesID: seriesID, SeriesIndex: nullFloat(md.SeriesIndex),
			CoverVersion: coverVersion, CoverColor: nullStr(color),
			AddedAt: now, UpdatedAt: now,
		})
		if err != nil {
			return err
		}
		for i, a := range md.Authors {
			sortName := a.FileAs
			if sortName == "" {
				sortName = AuthorSort(a.Name)
			}
			aid, err := q.UpsertAuthor(ctx, dbq.UpsertAuthorParams{Name: a.Name, SortName: sortName})
			if err != nil {
				return err
			}
			if err := q.AddBookAuthor(ctx, dbq.AddBookAuthorParams{BookID: id, AuthorID: aid, Position: int64(i)}); err != nil {
				return err
			}
		}
		// EPUB subjects are not stored as tags: Hardcover provides genres.
		if err := q.InsertBookFile(ctx, dbq.InsertBookFileParams{
			BookID: id, Format: "epub", Path: rel, Size: f.Size, Sha256: f.SHA256, CreatedAt: now,
		}); err != nil {
			return err
		}
		if skip {
			if _, err := tx.ExecContext(ctx, "INSERT INTO edition_skip VALUES(?)", id); err != nil {
				return err
			}
		}
		if dupOf != 0 {
			if _, err := tx.ExecContext(ctx, "INSERT INTO edition_pairs(newer,older,reason) VALUES(?,?,?)", id, dupOf, dupReason); err != nil {
				return err
			}
			item, err := review.AddTx(ctx, q, review.Item{Kind: KindDuplicate, BookID: id, OtherBookID: dupOf, Reason: dupReason})
			if err != nil {
				return err
			}
			itemID = item.ID
		}
		return nil
	})
	return id, itemID, err
}

// bookName is a file name without its book extensions ("X.kepub.epub" -> "X").
func bookName(name string) string {
	for {
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".epub" && ext != ".kepub" {
			return strings.TrimSpace(name)
		}
		name = name[:len(name)-len(ext)]
	}
}

// cleanMetadata fills gaps and tidies values before they are stored.
func cleanMetadata(md epub.Metadata, uploadName string) epub.Metadata {
	md.Title = strings.Join(strings.Fields(md.Title), " ")
	if md.Title == "" {
		md.Title = bookName(uploadName)
	}
	md.Description = htmlclean.Clean(md.Description)
	authors := md.Authors[:0]
	for _, a := range md.Authors {
		a.Name = strings.Join(strings.Fields(a.Name), " ")
		if a.Name == "" || strings.EqualFold(a.Name, "unknown") {
			continue
		}
		authors = append(authors, a)
	}
	md.Authors = authors
	return md
}

func readableEPUBError(err error) string {
	if errors.Is(err, epub.ErrNotEPUB) {
		return "not a readable EPUB: " + strings.TrimPrefix(err.Error(), epub.ErrNotEPUB.Error()+": ")
	}
	return err.Error()
}

// placeFile puts src at dst, as a hard link when possible (same disk, no
// copy) and otherwise as a copy. src stays until the database has the book.
func placeFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func nullFloat(f *float64) sql.NullFloat64 {
	if f == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *f, Valid: true}
}
