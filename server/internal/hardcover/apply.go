package hardcover

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"bookserver/internal/config"
	"bookserver/internal/covers"
	"bookserver/internal/htmlclean"
	"bookserver/internal/importer"
	"bookserver/internal/jobs"
	"bookserver/internal/store/dbq"
)

// Metadata from Hardcover. A linked book shows the details of its Hardcover
// book (title, authors, series, description, cover, …), as the settings
// say per field. The book file's own details are kept in book_metadata, so
// a book can go back to them: when it is unlinked, when the user asks for
// the file's details, or when a field's setting changes. What the owner set
// by hand lies on top of both (edits.go). The book file is never changed.

// KindApply is the job that applies (or takes back) Hardcover's details.
const KindApply = "hardcover.metadata"

const keyMetadata = "hardcover.metadata"

// FieldMode says how one detail is chosen.
type FieldMode string

const (
	Replace FieldMode = "replace" // Hardcover's value when it has one
	Fill    FieldMode = "fill"    // Hardcover's only when the file has none
	Off     FieldMode = "off"     // always the file's
)

// MetadataSettings say, per detail, where a linked book's value comes from.
type MetadataSettings struct {
	Title       FieldMode `json:"title"`
	Subtitle    FieldMode `json:"subtitle"`
	Authors     FieldMode `json:"authors"`
	Series      FieldMode `json:"series"`
	Description FieldMode `json:"description"`
	Cover       FieldMode `json:"cover"`
	Pages       FieldMode `json:"pages"`
	Published   FieldMode `json:"published"`
}

// DefaultMetadataSettings: Hardcover's details win (owner, 2026-12-15:
// metadata comes from Hardcover).
func DefaultMetadataSettings() MetadataSettings {
	return MetadataSettings{Replace, Replace, Replace, Replace, Replace, Replace, Replace, Replace}
}

func (m *MetadataSettings) fields() []*FieldMode {
	return []*FieldMode{&m.Title, &m.Subtitle, &m.Authors, &m.Series, &m.Description, &m.Cover, &m.Pages, &m.Published}
}

// Valid reports whether every field has a known mode.
func (m MetadataSettings) Valid() bool {
	for _, f := range m.fields() {
		if *f != Replace && *f != Fill && *f != Off {
			return false
		}
	}
	return true
}

// MetadataSettings returns the stored settings (defaults for missing fields).
func (s *Service) MetadataSettings(ctx context.Context) MetadataSettings {
	out := DefaultMetadataSettings()
	if v, err := s.setting(ctx, keyMetadata); err == nil && v != "" {
		var stored MetadataSettings
		if json.Unmarshal([]byte(v), &stored) == nil {
			def := DefaultMetadataSettings()
			for i, f := range stored.fields() {
				if *f == "" {
					*f = *def.fields()[i]
				}
			}
			if stored.Valid() {
				out = stored
			}
		}
	}
	return out
}

// SetMetadataSettings stores the settings and re-applies them to every
// linked book. The job is nil when nothing needs doing.
func (s *Service) SetMetadataSettings(ctx context.Context, m MetadataSettings) (*dbq.Job, error) {
	if !m.Valid() {
		return nil, fmt.Errorf("%w: unknown field mode", ErrBadSettings)
	}
	old := s.MetadataSettings(ctx)
	js, _ := json.Marshal(m)
	if err := s.putSetting(ctx, keyMetadata, string(js)); err != nil {
		return nil, err
	}
	if old == m {
		return nil, nil
	}
	j, err := s.EnqueueApply(ctx, ApplyParams{All: true, Force: true})
	return &j, err
}

var ErrBadSettings = errors.New("bad settings")

// SetMetadataSource makes a book show Hardcover's details ("hardcover") or
// keep the file's ("file"), and starts the job that does it.
func (s *Service) SetMetadataSource(ctx context.Context, bookID int64, source string) (dbq.Job, error) {
	if source != "file" && source != "hardcover" {
		return dbq.Job{}, fmt.Errorf("%w: source %q", ErrBadSettings, source)
	}
	b, err := s.Store.RQ.BookForMetadata(ctx, bookID)
	if err != nil {
		return dbq.Job{}, err
	}
	n, err := s.Store.WQ.SetBookMetadataSource(ctx, dbq.SetBookMetadataSourceParams{Source: source, BookID: bookID})
	if err != nil {
		return dbq.Job{}, err
	}
	if n == 0 && source == "file" {
		// Nothing was ever applied: remember the choice so it never is.
		fv, err := s.snapshot(ctx, b)
		if err != nil {
			return dbq.Job{}, err
		}
		js, _ := json.Marshal(fv)
		if err := s.Store.WQ.UpsertBookMetadata(ctx, dbq.UpsertBookMetadataParams{
			BookID: bookID, Source: "file", FileValues: string(js), FileCover: 0, AppliedAt: now(),
		}); err != nil {
			return dbq.Job{}, err
		}
	}
	s.publishLibrary([]int64{bookID})
	return s.EnqueueApply(ctx, ApplyParams{BookIDs: []int64{bookID}, Force: true})
}

// MetadataSource is "hardcover" when a book shows Hardcover's details.
func (s *Service) MetadataSource(ctx context.Context, bookID int64) string {
	m, err := s.Store.RQ.GetBookMetadata(ctx, bookID)
	if err == nil && m.HcBookID.Valid {
		return "hardcover"
	}
	return "file"
}

// ApplyParams select the books an apply job looks at.
type ApplyParams struct {
	BookIDs []int64 `json:"bookIds,omitempty"`
	All     bool    `json:"all,omitempty"`   // every book that is linked or shows Hardcover's details
	Force   bool    `json:"force,omitempty"` // apply again even when already applied
}

// EnqueueApply starts applying Hardcover's details.
func (s *Service) EnqueueApply(ctx context.Context, p ApplyParams) (dbq.Job, error) {
	if len(p.BookIDs) == 0 && !p.All {
		return dbq.Job{}, errors.New("give bookIds or all")
	}
	if p.All {
		if j, ok := s.activeJob(ctx, KindApply, func(raw json.RawMessage) bool {
			var q ApplyParams
			return json.Unmarshal(raw, &q) == nil && q.All && (q.Force || !p.Force)
		}); ok && j.Status == "queued" {
			return j, nil
		}
	}
	title := "Apply Hardcover details"
	if n := len(p.BookIDs); n == 1 {
		title = "Update a book's details"
	} else if n > 1 {
		title = fmt.Sprintf("Apply Hardcover details to %d books", n)
	}
	return s.Jobs.Enqueue(ctx, KindApply, title, p)
}

// applyDebounce collects decisions made in quick succession (a review
// session) into one job instead of one per book. Zero in tests.
var applyDebounce = 3 * time.Second

// applySoon applies Hardcover's details to these books shortly.
func (s *Service) applySoon(ids []int64) {
	if applyDebounce <= 0 {
		s.enqueueApplyQuietly(context.Background(), ids)
		return
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	s.applyPending = append(s.applyPending, ids...)
	if s.applyTimer == nil {
		s.applyTimer = time.AfterFunc(applyDebounce, func() {
			s.applyMu.Lock()
			pending := s.applyPending
			s.applyPending, s.applyTimer = nil, nil
			s.applyMu.Unlock()
			s.enqueueApplyQuietly(context.Background(), mergeIDs(pending, nil))
		})
	}
}

// enqueueApplyQuietly is EnqueueApply for background callers.
func (s *Service) enqueueApplyQuietly(ctx context.Context, ids []int64) {
	if len(ids) == 0 || s.Jobs == nil {
		return
	}
	if _, err := s.EnqueueApply(ctx, ApplyParams{BookIDs: ids}); err != nil && ctx.Err() == nil {
		slog.Warn("Could not queue Hardcover details for changed books", "code", "HC-905", "err", err)
	}
}

// refreshAppliedDetails applies the details again to linked books that show
// something else than they would now: Hardcover changed a detail or the main
// cover, or a cover could not be fetched. It compares with what the books
// show, so a change missed earlier is found too. Only after a full refresh: a
// picture that cannot be fetched is tried again every few hours, not every
// half hour.
func (s *Service) refreshAppliedDetails(ctx context.Context) {
	ids, err := s.Store.RQ.BooksForMetadataCheck(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "Could not look for changed details on Hardcover", "code", "HC-908", "err", err)
		}
		return
	}
	set := s.MetadataSettings(ctx)
	var dirty []int64
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		needed, err := s.appliedDetailsChanged(ctx, id, set)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
				slog.WarnContext(ctx, "Could not compare a book with its Hardcover details", "code", "HC-909", "book", id, "err", err)
			}
			continue
		}
		if needed {
			dirty = append(dirty, id)
		}
	}
	s.enqueueApplyQuietly(context.WithoutCancel(ctx), dirty)
}

// appliedDetailsChanged: would applying the cached details now change what
// the book shows? Never for a book that waits for its first apply.
func (s *Service) appliedDetailsChanged(ctx context.Context, id int64, set MetadataSettings) (bool, error) {
	b, meta, ok, fv, e, err := s.readDetails(ctx, id)
	if err != nil || !ok || meta.Source != "hardcover" || !b.HardcoverID.Valid || meta.HcBookID != b.HardcoverID {
		return false, err
	}
	hc, err := s.Store.RQ.GetHCBook(ctx, b.HardcoverID.Int64)
	if err != nil {
		return false, err
	}
	d, err := s.linkedDetails(ctx, id, fv, hc, set)
	if err != nil {
		return false, err
	}
	return s.needsApply(ctx, b, meta, e, hc, d)
}

// linkedDetails are the details of a linked book, without the owner's edits.
func (s *Service) linkedDetails(ctx context.Context, id int64, fv fileValues, hc dbq.HcBook, set MetadataSettings) (details, error) {
	m, err := s.Store.RQ.GetHCMatch(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return details{}, err
	}
	b := bookFromRow(hc)
	if b.Title == placeholderTitle(b.ID) {
		b.Title = "" // not its title
	}
	return merge(fv, b, set, m.State == "confirmed"), nil
}

// needsApply: d, with the owner's edits, is not what the book shows, or its
// automatic cover was not decided with Hardcover's present picture. An empty
// AutoCoverUrl is one that could not be fetched, or was decided before that
// was kept.
func (s *Service) needsApply(ctx context.Context, b dbq.BookForMetadataRow, meta dbq.BookMetadatum, e Edits, hc dbq.HcBook, d details) (bool, error) {
	if e.Cover == nil && d.cover == "hardcover" && s.paths() != nil && meta.AutoCoverUrl != hc.ImageUrl {
		return true, nil
	}
	shown, err := s.snapshot(ctx, b)
	if err != nil {
		return false, err
	}
	want := d.fileValues
	e.over(&want)
	// Only what Hardcover supplies. Series and authors are one entry however
	// they are capitalised, so the spelling shown can be another than asked for.
	want.Authors = slices.Clone(want.Authors)
	for i := len(want.Authors) - 1; i > 0; i-- {
		if slices.ContainsFunc(want.Authors[:i], func(a string) bool { return sameName(a, want.Authors[i]) }) {
			want.Authors = slices.Delete(want.Authors, i, i+1)
		}
	}
	samePosition := want.SeriesIndex == nil && shown.SeriesIndex == nil ||
		want.SeriesIndex != nil && shown.SeriesIndex != nil && *want.SeriesIndex == *shown.SeriesIndex
	same := want.Title == shown.Title && want.Subtitle == shown.Subtitle &&
		want.Description == shown.Description && want.Published == shown.Published && want.Pages == shown.Pages &&
		sameName(want.Series, shown.Series) && samePosition && slices.EqualFunc(want.Authors, shown.Authors, sameName)
	return !same, nil
}

// sameName compares names the way the database does (COLLATE NOCASE: only
// the letters a to z are alike in capitals).
func sameName(a, b string) bool {
	return len(a) == len(b) && asciiLower(a) == asciiLower(b)
}

func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

type applyResult struct {
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
	Failed    int `json:"failed"`
}

func (s *Service) runApply(ctx context.Context, r *jobs.Run) (any, error) {
	var p ApplyParams
	if err := r.Decode(&p); err != nil {
		return nil, err
	}
	ids := p.BookIDs
	if p.All {
		var err error
		if p.Force {
			ids, err = s.Store.RQ.LinkedBookIDs(ctx)
			if err == nil {
				var more []int64
				more, err = s.Store.RQ.BooksNeedingMetadata(ctx)
				ids = mergeIDs(ids, more)
			}
		} else {
			ids, err = s.Store.RQ.BooksNeedingMetadata(ctx)
		}
		if err != nil {
			return nil, err
		}
	}
	set := s.MetadataSettings(ctx)
	var res applyResult
	var changed []int64
	flush := func() {
		s.publishLibrary(changed)
		changed = nil
	}
	defer flush()

	// Fetch fresh details for the Hardcover books involved, 100 per request.
	const chunk = 100
	for start := 0; start < len(ids); start += chunk {
		part := ids[start:min(start+chunk, len(ids))]
		complete := s.refreshDetails(ctx, part)
		for i, id := range part {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			n := start + i
			r.Progress(float64(n)/float64(max(len(ids), 1)), fmt.Sprintf("Book %d of %d", n+1, len(ids)))
			did, err := s.applyFetched(ctx, id, set, p.Force, complete)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				res.Unchanged++ // deleted meanwhile
			case err != nil:
				if ctx.Err() != nil {
					return res, ctx.Err()
				}
				slog.WarnContext(ctx, "Could not apply Hardcover details to a book", "code", "HC-240", "book", id, "err", err)
				res.Failed++
			case did:
				res.Updated++
				changed = append(changed, id)
				if len(changed) >= 20 {
					flush()
				}
			default:
				res.Unchanged++
			}
		}
	}
	msg := fmt.Sprintf("%d updated", res.Updated)
	if res.Failed > 0 {
		msg += fmt.Sprintf(", %d failed", res.Failed)
	}
	r.Progress(1, msg)
	return res, nil
}

// refreshDetails fetches the full details of the Hardcover books linked to
// these library books (one request for up to 100). What search results
// left in the cache can be incomplete (no page count, a shorter
// description). Return the IDs fetched in full. Without a token initial
// links and explicit requests can still use the cache.
func (s *Service) refreshDetails(ctx context.Context, bookIDs []int64) map[int64]bool {
	complete := make(map[int64]bool)
	if s.Client == nil || !s.Client.HasToken() {
		return complete
	}
	var want []int64
	for _, id := range bookIDs {
		b, err := s.Store.RQ.BookForMetadata(ctx, id)
		if err != nil || !b.HardcoverID.Valid || slices.Contains(want, b.HardcoverID.Int64) {
			continue
		}
		// Of a merged or deleted record, what is known stays (gone.go).
		if r, err := s.Store.RQ.GetHCBook(ctx, b.HardcoverID.Int64); err == nil && (r.CanonicalID.Valid || r.Gone == 1) {
			continue
		}
		want = append(want, b.HardcoverID.Int64)
	}
	if len(want) == 0 {
		return complete
	}
	books, err := s.Client.Books(ctx, Background, want)
	if err != nil {
		slog.WarnContext(ctx, "Could not fetch book details from Hardcover", "code", "HC-250", "err", err)
		return complete
	}
	if err := s.saveBooks(ctx, books); err != nil {
		slog.WarnContext(ctx, "Could not save book details from Hardcover", "code", "HC-906", "err", err)
		return complete
	}

	for _, b := range books {
		if b.Complete {
			complete[b.ID] = true
		}
	}
	return complete
}

// fileValues are a book's details as its file had them.
type fileValues struct {
	Title       string   `json:"title"`
	SortTitle   string   `json:"sortTitle"`
	Subtitle    string   `json:"subtitle,omitempty"`
	Description string   `json:"description,omitempty"`
	Published   string   `json:"published,omitempty"`
	Pages       int64    `json:"pages,omitempty"`
	Authors     []string `json:"authors"`
	Series      string   `json:"series,omitempty"`
	SeriesIndex *float64 `json:"seriesIndex,omitempty"`
	HadCover    bool     `json:"hadCover"`

	// Hardcover's books have no such details; they are here because they can
	// be edited by hand.
	Language  string `json:"language,omitempty"`
	Publisher string `json:"publisher,omitempty"`
	ISBN      string `json:"isbn,omitempty"`
}

func (s *Service) snapshot(ctx context.Context, b dbq.BookForMetadataRow) (fileValues, error) {
	return snapshot(ctx, s.Store.RQ, b)
}

// snapshot reads the details a book shows now. They are the file's as long
// as nothing was applied to the book (it has no book_metadata row).
func snapshot(ctx context.Context, q *dbq.Queries, b dbq.BookForMetadataRow) (fileValues, error) {
	fv := fileValues{
		Title: b.Title, SortTitle: b.SortTitle, Subtitle: b.Subtitle.String, Description: b.Description.String,
		Published: b.PublishedDate.String, Pages: b.PageCount.Int64, HadCover: b.CoverVersion > 0,
		SeriesIndex: floatP(b.SeriesIndex), Authors: []string{},
		Language: b.Language.String, Publisher: b.Publisher.String, ISBN: b.Isbn.String,
	}
	if b.SeriesID.Valid {
		name, err := q.SeriesName(ctx, b.SeriesID.Int64)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fv, err
		}
		fv.Series = name
	}
	authors, err := q.AuthorsForBooks(ctx, []int64{b.ID})
	if err != nil {
		return fv, err
	}
	for _, a := range authors {
		fv.Authors = append(fv.Authors, a.Name)
	}
	return fv, nil
}

// details are what a book shows.
type details struct {
	fileValues
	cover string // "file", "hardcover"
}

// merge picks each detail from the file or from Hardcover.
// confirmed means the user picked this Hardcover book themselves, so its
// title is taken even when it reads quite differently.
func merge(fv fileValues, hc Book, set MetadataSettings, confirmed bool) details {
	d := details{fileValues: fv, cover: "file"}
	pick := func(mode FieldMode, fileEmpty, hcEmpty bool) bool {
		switch mode {
		case Replace:
			return !hcEmpty
		case Fill:
			return fileEmpty && !hcEmpty
		}
		return false
	}
	// A title in another language (a translation Hardcover keeps as its
	// own book) is not taken over a title from the file on an automatic match.
	if pick(set.Title, strings.TrimSpace(fv.Title) == "", strings.TrimSpace(hc.Title) == "") &&
		(fv.Title == "" || confirmed || TitleSimilarity(fv.Title, fv.Subtitle, hc.Title, hc.Subtitle) >= minTitleSim) {
		d.Title, d.SortTitle = hc.Title, "" // worked out with the language when written
	}
	if pick(set.Subtitle, fv.Subtitle == "", hc.Subtitle == "") {
		d.Subtitle = hc.Subtitle
	}
	// Hardcover sometimes lists only the first of several authors; then the
	// file's list stays.
	if hcAuthors := normalizeAuthors(hc.Authors); pick(set.Authors, len(fv.Authors) == 0, len(hcAuthors) == 0) &&
		len(hcAuthors) >= len(fv.Authors) {
		d.Authors = hcAuthors
	}
	if pick(set.Series, fv.Series == "", hc.SeriesName == "") {
		d.Series, d.SeriesIndex = hc.SeriesName, hc.SeriesPosition
	}
	if desc := htmlclean.Clean(hc.Description); pick(set.Description, fv.Description == "", desc == "") {
		d.Description = desc
	}
	if pick(set.Pages, fv.Pages == 0, hc.Pages <= 0) {
		d.Pages = int64(hc.Pages)
	}
	if hc.ReleaseYear > 0 {
		year := fmt.Sprintf("%04d", hc.ReleaseYear)
		if pick(set.Published, fv.Published == "", false) && !strings.HasPrefix(fv.Published, year) {
			d.Published = year // a fuller date of the same year from the file stays
		}
	}
	if pick(set.Cover, !fv.HadCover, hc.ImageURL == "") {
		d.cover = "hardcover"
	}
	return d
}

// minTitleSim is how alike Hardcover's title must be to the file's to
// replace it (spelling, punctuation and subtitles differ; languages don't).
const minTitleSim = 0.5

var (
	spaces      = regexp.MustCompile(`\s+`)
	joinedInits = regexp.MustCompile(`\b(\p{Lu})\.(\p{Lu})`)
)

// normalizeAuthors tidies names the way imported books have them, so the
// same person is one author: "J.S.  Dewes" -> "J. S. Dewes".
func normalizeAuthors(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		n = spaces.ReplaceAllString(strings.TrimSpace(n), " ")
		for joinedInits.MatchString(n) {
			n = joinedInits.ReplaceAllString(n, "$1. $2")
		}
		if n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// applyOne brings one book in line with its link, source and the settings.
// It reports whether anything changed.
func (s *Service) applyOne(ctx context.Context, id int64, set MetadataSettings, force bool) (bool, error) {
	return s.applyFetched(ctx, id, set, force, nil)
}

// applyFetched is applyOne after a try to fetch the full details. complete
// holds the Hardcover books that worked for: what else is in the cache may
// be a search result with details missing, and does not replace details
// applied before. nil: no try was made, the cache is good enough.
func (s *Service) applyFetched(ctx context.Context, id int64, set MetadataSettings, force bool, complete map[int64]bool) (bool, error) {
	b, meta, hasMeta, fv, e, err := s.readDetails(ctx, id)
	if err != nil {
		return false, err
	}

	useHC := b.HardcoverID.Valid && !(hasMeta && meta.Source == "file")
	if !useHC {
		if (!hasMeta || !meta.HcBookID.Valid) && meta.HcCover == 0 && (!force || e.empty()) {
			return false, nil // shows the file's details already
		}
		if !hasMeta {
			js, _ := json.Marshal(fv)
			meta = dbq.BookMetadatum{BookID: id, Source: "hardcover", FileValues: string(js)}
		}
		if err := s.write(ctx, b, meta, details{fileValues: fv, cover: "file"}, false); err != nil {
			return false, err
		}
		return true, nil
	}

	hcID := b.HardcoverID.Int64
	applied := hasMeta && meta.HcBookID.Valid && meta.HcBookID.Int64 == hcID
	if applied && !force && complete != nil && !complete[hcID] {
		return false, nil
	}
	row, err := s.Store.RQ.GetHCBook(ctx, hcID)
	if applied && !force && errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("hardcover book %d not cached yet", hcID)
	}
	if err != nil {
		return false, err
	}
	if !hasMeta {
		js, _ := json.Marshal(fv)
		meta = dbq.BookMetadatum{BookID: id, Source: "hardcover", FileValues: string(js)}
	}
	d, err := s.linkedDetails(ctx, id, fv, row, set)
	if err != nil {
		return false, err
	}
	if applied && !force {
		if needed, err := s.needsApply(ctx, b, meta, e, row, d); err != nil || !needed {
			return false, err
		}
	}
	if err := s.write(ctx, b, meta, d, true); err != nil {
		return false, err
	}
	return true, nil
}

// readDetails reads a book with what is known about its details, as one
// consistent picture: an edit made in between would otherwise be taken for
// the file's own details when the book has no book_metadata row yet.
func (s *Service) readDetails(ctx context.Context, id int64) (b dbq.BookForMetadataRow, meta dbq.BookMetadatum, hasMeta bool, fv fileValues, e Edits, err error) {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	q := s.Store.RQ
	if b, err = q.BookForMetadata(ctx, id); err != nil {
		return
	}
	if meta, hasMeta, fv, err = fileDetails(ctx, q, b); err != nil {
		return
	}
	e, err = loadEdits(ctx, q, id)
	return
}

// fileDetails returns a book's details as its file had them, and its
// book_metadata row if it has one.
func fileDetails(ctx context.Context, q *dbq.Queries, b dbq.BookForMetadataRow) (meta dbq.BookMetadatum, hasMeta bool, fv fileValues, err error) {
	meta, err = q.GetBookMetadata(ctx, b.ID)
	switch {
	case err == nil:
		if err = json.Unmarshal([]byte(meta.FileValues), &fv); err != nil {
			err = fmt.Errorf("stored file details: %w", err)
		}
		return meta, true, fv, err
	case errors.Is(err, sql.ErrNoRows):
		fv, err = snapshot(ctx, q, b)
		return dbq.BookMetadatum{}, false, fv, err
	}
	return
}

// setFileISBN puts an ISBN into the file's details kept in meta; replace
// says whether it may take the place of another one.
func setFileISBN(meta *dbq.BookMetadatum, isbn string, replace bool) (changed bool, err error) {
	var fv fileValues
	if err := json.Unmarshal([]byte(meta.FileValues), &fv); err != nil {
		return false, fmt.Errorf("stored file details: %w", err)
	}
	if fv.ISBN == isbn || fv.ISBN != "" && !replace {
		return false, nil
	}
	fv.ISBN = isbn
	js, err := json.Marshal(fv)
	meta.FileValues = string(js)
	return true, err
}

// refreshFileISBN reads the file's ISBN again before meta, read earlier, is
// stored: matching may have found one inside the book while a cover was
// downloading (foundISBN).
func refreshFileISBN(ctx context.Context, q *dbq.Queries, meta *dbq.BookMetadatum) (string, error) {
	b, err := q.BookForMetadata(ctx, meta.BookID)
	if err != nil {
		return "", err
	}
	_, _, fv, err := fileDetails(ctx, q, b)
	if err != nil {
		return "", err
	}
	_, err = setFileISBN(meta, fv.ISBN, true)
	return fv.ISBN, err
}

// write stores the chosen details (and cover) of a book, with what was set
// by hand on top.
func (s *Service) write(ctx context.Context, b dbq.BookForMetadataRow, meta dbq.BookMetadatum, d details, fromHC bool) error {
	paths := s.paths()
	t := now()

	// A cover chosen by hand wins over the settings. Only jobs of this lane
	// change it, so it is still the same in the transaction below.
	chosen, err := loadEdits(ctx, s.Store.RQ, b.ID)
	if err != nil {
		return err
	}
	if chosen.Cover != nil {
		d.cover = "file"
		if chosen.Cover.Source == CoverHardcover {
			d.cover = "chosen"
		}
	}

	// Cover first: files outside the database, then the version bump below.
	//
	// meta.HcCover = 1 means the cover shown is the one of meta.HcBookID.
	// When this book's Hardcover cover cannot be used (download failed,
	// unreadable, or worse than the file's) while another Hardcover book's
	// cover is showing (a relink), that cover goes too: it would be kept as
	// if it were this book's and never fetched again (BS-35).
	//
	// meta.AutoCoverUrl is the main picture the automatic cover was decided
	// with, so another one on Hardcover is noticed (needsApply).
	var newColor *string
	if d.cover != "hardcover" {
		meta.AutoCoverUrl = sql.NullString{}
	}
	backToFile := func() error {
		color, err := showFileCover(paths, b.Uuid, &meta)
		if err == nil {
			newColor = &color
		}
		return err
	}
	switch {
	case d.cover == "chosen" && paths != nil:
		url := chosen.Cover.URL
		if meta.HcCover == 1 && meta.CoverUrl.String == url {
			break // already showing it
		}
		// Not showing it although it was chosen: another edition's file took
		// this book's place, with a cover folder of its own.
		data, err := s.download(ctx, url)
		if err == nil {
			var color string
			if color, err = showOtherCover(paths, b.Uuid, &meta, d.HadCover, data, url); err == nil {
				newColor = &color
			}
		}
		if err != nil {
			slog.WarnContext(ctx, fmt.Sprintf("Could not get the cover you chose for %q; the current cover stays", b.Title), "code", "HC-262", "book", b.ID, "err", err)
		}
	case d.cover == "hardcover" && paths != nil:
		hc, err := s.Store.RQ.GetHCBook(ctx, b.HardcoverID.Int64)
		if err != nil {
			return err
		}
		sameBook := meta.HcBookID.Valid && meta.HcBookID.Int64 == hc.ID && !meta.CoverUrl.Valid
		if !sameBook {
			meta.AutoCoverUrl = sql.NullString{}
		}
		if meta.HcCover == 1 && sameBook && meta.AutoCoverUrl == hc.ImageUrl {
			break // already showing this cover
		}
		otherHC := meta.HcCover == 1 && !sameBook // another Hardcover book's cover is showing, or one chosen before
		data, err := s.download(ctx, hc.ImageUrl.String)
		if err == nil {
			if _, _, derr := image.DecodeConfig(bytes.NewReader(data)); derr != nil {
				err = fmt.Errorf("not a picture: %w", derr)
			}
		}
		if err != nil {
			slog.WarnContext(ctx, fmt.Sprintf("Could not download the Hardcover cover for %q; the current cover stays", b.Title), "code", "HC-260", "book", b.ID, "err", err)
			if otherHC {
				if err := backToFile(); err != nil {
					return err
				}
			}
			break // keep whatever is shown
		}
		if d.HadCover && !betterCover(paths, b.Uuid, meta.FileCover == 1, data) {
			if meta.HcCover == 1 {
				if err := backToFile(); err != nil {
					return err
				}
			}
			meta.AutoCoverUrl = hc.ImageUrl
			break
		}
		showing, _ := os.ReadFile(paths.CoverPath(b.Uuid, "full"))
		color, err := showOtherCover(paths, b.Uuid, &meta, d.HadCover, data, "")
		if err != nil {
			slog.WarnContext(ctx, fmt.Sprintf("The Hardcover cover for %q could not be used; the current cover stays", b.Title), "code", "HC-261", "book", b.ID, "err", err)
			if otherHC {
				if err := backToFile(); err != nil {
					return err
				}
			}
			break
		}
		meta.AutoCoverUrl = hc.ImageUrl
		if saved, err := os.ReadFile(paths.CoverPath(b.Uuid, "full")); sameBook && b.CoverVersion > 0 && err == nil && bytes.Equal(saved, showing) {
			break // the same picture under another address: nothing new for the Kobo
		}
		newColor = &color
	case meta.HcCover == 1 && paths != nil:
		// Back to the file's cover (or none).
		if err := backToFile(); err != nil {
			return err
		}
	}

	meta.HcBookID = sql.NullInt64{}
	if fromHC {
		meta.HcBookID = b.HardcoverID
	}
	meta.AppliedAt = t
	unlinked := false
	err = s.Store.InTx(ctx, func(q *dbq.Queries, _ *sql.Tx) error {
		// Read again: the owner may have edited the book while a cover was
		// downloading.
		e, err := loadEdits(ctx, q, b.ID)
		if err != nil {
			return err
		}
		unlinked = !fromHC && meta.Source == "hardcover" && e.empty()
		d := d
		if d.ISBN, err = refreshFileISBN(ctx, q, &meta); err != nil {
			return err
		}
		e.over(&d.fileValues)
		if err := writeDetails(ctx, q, b.ID, d.fileValues, t); err != nil {
			return err
		}
		if newColor != nil {
			if *newColor == "" {
				if err := q.RemoveBookCover(ctx, dbq.RemoveBookCoverParams{UpdatedAt: t, ID: b.ID}); err != nil {
					return err
				}
			} else if err := q.SetBookCover(ctx, dbq.SetBookCoverParams{CoverColor: nullStr(*newColor), UpdatedAt: t, ID: b.ID}); err != nil {
				return err
			}
		}
		if unlinked {
			// Back to plain, as if nothing was ever applied.
			if err := q.DeleteBookMetadata(ctx, b.ID); err != nil {
				return err
			}
		} else if err := q.UpsertBookMetadata(ctx, dbq.UpsertBookMetadataParams{
			BookID: b.ID, Source: meta.Source, HcBookID: meta.HcBookID, FileValues: meta.FileValues,
			FileCover: meta.FileCover, HcCover: meta.HcCover, CoverUrl: meta.CoverUrl, AutoCoverUrl: meta.AutoCoverUrl, AppliedAt: t,
		}); err != nil {
			return err
		}
		if err := q.PruneAuthors(ctx); err != nil {
			return err
		}
		return q.PruneSeries(ctx)
	})
	if err == nil && unlinked && meta.FileCover == 1 && paths != nil {
		os.Remove(paths.CoverPath(b.Uuid, "file")) // full.jpg is the file's cover again
	}
	return err
}

// writeDetails writes every detail of a book (not its cover).
func writeDetails(ctx context.Context, q *dbq.Queries, id int64, d fileValues, t time.Time) error {
	var seriesID sql.NullInt64
	if d.Series != "" {
		sid, err := q.UpsertSeries(ctx, dbq.UpsertSeriesParams{Name: d.Series, SortName: importer.SortTitle(d.Series, d.Language)})
		if err != nil {
			return err
		}
		seriesID = sql.NullInt64{Int64: sid, Valid: true}
	}
	sortTitle := d.SortTitle
	if sortTitle == "" {
		sortTitle = importer.SortTitle(d.Title, d.Language)
	}
	if err := q.UpdateBookDetails(ctx, dbq.UpdateBookDetailsParams{
		Title: d.Title, SortTitle: sortTitle, Subtitle: nullStr(d.Subtitle), Description: nullStr(d.Description),
		PublishedDate: nullStr(d.Published), PageCount: sql.NullInt64{Int64: d.Pages, Valid: d.Pages > 0},
		SeriesID: seriesID, SeriesIndex: nullFloat(d.SeriesIndex),
		Language: nullStr(d.Language), Publisher: nullStr(d.Publisher), Isbn: nullStr(d.ISBN), UpdatedAt: t, ID: id,
	}); err != nil {
		return err
	}
	if err := q.ClearBookAuthors(ctx, id); err != nil {
		return err
	}
	for i, name := range d.Authors {
		aid, err := q.UpsertAuthor(ctx, dbq.UpsertAuthorParams{Name: name, SortName: importer.AuthorSort(name)})
		if err != nil {
			return err
		}
		if err := q.AddBookAuthor(ctx, dbq.AddBookAuthorParams{BookID: id, AuthorID: aid, Position: int64(i)}); err != nil {
			return err
		}
	}
	return nil
}

// showFileCover puts the file's own cover back (or none, when it has none)
// and returns its colour ("" without a cover).
func showFileCover(p *config.Paths, uuid string, meta *dbq.BookMetadatum) (string, error) {
	color := ""
	if meta.FileCover == 1 {
		data, err := os.ReadFile(p.CoverPath(uuid, "file"))
		if err != nil {
			return "", err
		}
		res, err := covers.Save(*p, uuid, data)
		if err != nil {
			return "", err
		}
		color = res.Color
	} else {
		os.Remove(p.CoverPath(uuid, "full"))
		os.Remove(p.CoverPath(uuid, "thumb"))
		os.Remove(p.CoverPath(uuid, "small"))
	}
	meta.HcCover, meta.CoverUrl = 0, sql.NullString{}
	return color, nil
}

// showOtherCover shows a picture from Hardcover and keeps the file's own
// cover beside it (file.jpg) the first time. url is set for a picture
// chosen by hand.
func showOtherCover(p *config.Paths, uuid string, meta *dbq.BookMetadatum, hadCover bool, data []byte, url string) (string, error) {
	if hadCover && meta.FileCover == 0 {
		if err := copyFile(p.CoverPath(uuid, "full"), p.CoverPath(uuid, "file")); err != nil {
			return "", fmt.Errorf("keep the file's cover: %w", err)
		}
		meta.FileCover = 1
	}
	res, err := covers.Save(*p, uuid, data)
	if err != nil {
		return "", err
	}
	meta.HcCover, meta.CoverUrl = 1, nullStr(url)
	return res.Color, nil
}

func (s *Service) paths() *config.Paths {
	if s.DataDir == "" {
		return nil
	}
	p := config.NewPaths(s.DataDir)
	return &p
}

// coverHTTP downloads cover images (Hardcover's CDN, not its API).
var coverHTTP = &http.Client{Timeout: 45 * time.Second}

const maxCoverBytes = 25 << 20

func (s *Service) download(ctx context.Context, url string) ([]byte, error) {
	if url == "" {
		return nil, errors.New("no image")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "BookServer")
	resp, err := coverHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cover: %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCoverBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCoverBytes {
		return nil, covers.ErrTooLarge
	}
	return data, nil
}

// betterCover decides whether Hardcover's image should replace the file's
// cover: it does unless it is clearly smaller (under 3/4 of the height),
// so a crisp cover from the book is not swapped for a blurry one.
func betterCover(p *config.Paths, bookUUID string, haveFileCopy bool, data []byte) bool {
	hc, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return false
	}
	path := p.CoverPath(bookUUID, "full")
	if haveFileCopy {
		path = p.CoverPath(bookUUID, "file")
	}
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	own, _, err := image.DecodeConfig(f)
	if err != nil {
		return true
	}
	return hc.Height*4 >= own.Height*3
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func mergeIDs(a, b []int64) []int64 {
	seen := map[int64]bool{}
	out := make([]int64, 0, len(a)+len(b))
	for _, x := range append(append([]int64{}, a...), b...) {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
