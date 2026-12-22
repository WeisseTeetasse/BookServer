package hardcover

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"math"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"bookserver/internal/htmlclean"
	"bookserver/internal/importer"
	"bookserver/internal/jobs"
	"bookserver/internal/store/dbq"
)

// Details set by hand (owner, 2026-12-22). They are kept per field in
// book_edits and lie on top of the file's and Hardcover's details: write
// (apply.go) puts them there every time, so a sync, a new link, a settings
// change or another edition's file never overwrites them. Resetting a field
// forgets the edit and shows the automatic value again. Nothing here goes to
// Hardcover.

// Edits are the details of a book set by hand; nil means automatic.
type Edits struct {
	Title       *string      `json:"title,omitempty"`
	Subtitle    *string      `json:"subtitle,omitempty"`
	Authors     *[]string    `json:"authors,omitempty"`
	Series      *SeriesEdit  `json:"series,omitempty"`
	Description *string      `json:"description,omitempty"`
	Published   *string      `json:"publishedDate,omitempty"`
	Pages       *int64       `json:"pageCount,omitempty"`
	Publisher   *string      `json:"publisher,omitempty"`
	Language    *string      `json:"language,omitempty"`
	ISBN        *string      `json:"isbn,omitempty"`
	Cover       *CoverChoice `json:"cover,omitempty"`
}

// SeriesEdit is a series and the book's place in it; no name means the book
// is in no series.
type SeriesEdit struct {
	Name  string   `json:"name"`
	Index *float64 `json:"index,omitempty"`
}

// Where a book's cover comes from.
const (
	CoverAutomatic = "automatic" // as the metadata settings say
	CoverFile      = "file"
	CoverHardcover = "hardcover"
)

// CoverChoice is a cover picked by hand.
type CoverChoice struct {
	Source string `json:"source"`        // CoverFile, CoverHardcover
	URL    string `json:"url,omitempty"` // the picture on Hardcover's servers
}

// ErrBadEdit is an edit that cannot be saved; its text says why.
var ErrBadEdit = errors.New("not saved")

func badEdit(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadEdit, fmt.Sprintf(format, a...))
}

// editField is one detail that can be edited.
type editField struct {
	name  string
	isSet func(e *Edits) bool
	clear func(e *Edits)
	// put writes the edited value (isSet) into d.
	put func(e *Edits, d *fileValues)
	// take copies this detail from src.
	take func(d *fileValues, src fileValues)
	same func(a, b fileValues) bool
}

func textField(name string, edit func(*Edits) **string, value func(*fileValues) *string) editField {
	return editField{
		name:  name,
		isSet: func(e *Edits) bool { return *edit(e) != nil },
		clear: func(e *Edits) { *edit(e) = nil },
		put:   func(e *Edits, d *fileValues) { *value(d) = **edit(e) },
		take:  func(d *fileValues, src fileValues) { *value(d) = *value(&src) },
		same:  func(a, b fileValues) bool { return *value(&a) == *value(&b) },
	}
}

// editFields are the details that can be edited, by their names in the API.
var editFields = []editField{
	textField("title", func(e *Edits) **string { return &e.Title }, func(d *fileValues) *string { return &d.Title }),
	textField("subtitle", func(e *Edits) **string { return &e.Subtitle }, func(d *fileValues) *string { return &d.Subtitle }),
	{
		name:  "authors",
		isSet: func(e *Edits) bool { return e.Authors != nil },
		clear: func(e *Edits) { e.Authors = nil },
		put:   func(e *Edits, d *fileValues) { d.Authors = *e.Authors },
		take:  func(d *fileValues, src fileValues) { d.Authors = src.Authors },
		same:  func(a, b fileValues) bool { return slices.Equal(a.Authors, b.Authors) },
	},
	{
		name:  "series",
		isSet: func(e *Edits) bool { return e.Series != nil },
		clear: func(e *Edits) { e.Series = nil },
		put:   func(e *Edits, d *fileValues) { d.Series, d.SeriesIndex = e.Series.Name, e.Series.Index },
		take:  func(d *fileValues, src fileValues) { d.Series, d.SeriesIndex = src.Series, src.SeriesIndex },
		same: func(a, b fileValues) bool {
			return a.Series == b.Series && (a.SeriesIndex == nil) == (b.SeriesIndex == nil) &&
				(a.SeriesIndex == nil || *a.SeriesIndex == *b.SeriesIndex)
		},
	},
	textField("description", func(e *Edits) **string { return &e.Description }, func(d *fileValues) *string { return &d.Description }),
	textField("publishedDate", func(e *Edits) **string { return &e.Published }, func(d *fileValues) *string { return &d.Published }),
	{
		name:  "pageCount",
		isSet: func(e *Edits) bool { return e.Pages != nil },
		clear: func(e *Edits) { e.Pages = nil },
		put:   func(e *Edits, d *fileValues) { d.Pages = *e.Pages },
		take:  func(d *fileValues, src fileValues) { d.Pages = src.Pages },
		same:  func(a, b fileValues) bool { return a.Pages == b.Pages },
	},
	textField("publisher", func(e *Edits) **string { return &e.Publisher }, func(d *fileValues) *string { return &d.Publisher }),
	textField("language", func(e *Edits) **string { return &e.Language }, func(d *fileValues) *string { return &d.Language }),
	textField("isbn", func(e *Edits) **string { return &e.ISBN }, func(d *fileValues) *string { return &d.ISBN }),
}

func (e Edits) empty() bool { return e.Cover == nil && len(e.Fields()) == 0 }

// Fields names the details set by hand (without the cover).
func (e Edits) Fields() []string {
	out := []string{}
	for _, f := range editFields {
		if f.isSet(&e) {
			out = append(out, f.name)
		}
	}
	return out
}

// over puts the edited details on top of d.
func (e Edits) over(d *fileValues) {
	title := d.Title
	for _, f := range editFields {
		if f.isSet(&e) {
			f.put(&e, d)
		}
	}
	if d.Title != title {
		d.SortTitle = "" // worked out from the new title when written
	}
}

func loadEdits(ctx context.Context, q *dbq.Queries, bookID int64) (Edits, error) {
	var e Edits
	js, err := q.GetBookEdits(ctx, bookID)
	if errors.Is(err, sql.ErrNoRows) {
		return e, nil
	}
	if err != nil {
		return e, err
	}
	if err := json.Unmarshal([]byte(js), &e); err != nil {
		return e, fmt.Errorf("stored edits: %w", err)
	}
	return e, nil
}

func saveEdits(ctx context.Context, q *dbq.Queries, bookID int64, e Edits, t time.Time) error {
	if e.empty() {
		return q.DeleteBookEdits(ctx, bookID)
	}
	js, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return q.PutBookEdits(ctx, dbq.PutBookEditsParams{BookID: bookID, Edits: string(js), UpdatedAt: t})
}

var (
	dateRE     = regexp.MustCompile(`^\d{4}(-\d{2}(-\d{2})?)?$`)
	languageRE = regexp.MustCompile(`^[A-Za-z]{2,3}([-_][A-Za-z0-9]{2,8})*$`)
)

const maxPages = 100_000

// clean tidies what was typed and refuses what cannot be right.
func (e *Edits) clean() error {
	line := func(p *string) {
		if p != nil {
			*p = strings.TrimSpace(spaces.ReplaceAllString(*p, " "))
		}
	}
	for _, p := range []*string{e.Title, e.Subtitle, e.Published, e.Publisher, e.Language, e.ISBN} {
		line(p)
	}
	if e.Title != nil && *e.Title == "" {
		return badEdit("a book needs a title")
	}
	if e.Authors != nil {
		a := normalizeAuthors(*e.Authors)
		e.Authors = &a
	}
	if s := e.Series; s != nil {
		line(&s.Name)
		if s.Name == "" {
			s.Index = nil
		}
		if s.Index != nil && (*s.Index < 0 || math.IsNaN(*s.Index) || math.IsInf(*s.Index, 0)) {
			return badEdit("the number in the series cannot be negative")
		}
	}
	if e.Description != nil {
		*e.Description = htmlclean.Clean(*e.Description)
	}
	if p := e.Published; p != nil && *p != "" {
		if !dateRE.MatchString(*p) {
			return badEdit("%q is not a date like 1968, 1968-11 or 1968-11-05", *p)
		}
		if _, err := time.Parse("2006-01-02"[:len(*p)], *p); err != nil {
			return badEdit("%q is not a real date", *p)
		}
	}
	if e.Pages != nil && (*e.Pages < 0 || *e.Pages > maxPages) {
		return badEdit("the page count must be between 0 and %d", maxPages)
	}
	if l := e.Language; l != nil && *l != "" && !languageRE.MatchString(*l) {
		return badEdit("%q is not a language code like en or de", *l)
	}
	if e.ISBN != nil && *e.ISBN != "" {
		n := NormalizeISBN(*e.ISBN)
		if n == "" {
			return badEdit("%q is not a valid ISBN", *e.ISBN)
		}
		*e.ISBN = n
	}
	return nil
}

// DetailValues are the details of one book.
type DetailValues = fileValues

// BookDetails are a book's editable details.
type BookDetails struct {
	Values    DetailValues // as shown
	Automatic DetailValues // as they would be without edits
	Edited    []string     // names of the fields set by hand
}

// automatic works out a book's details without edits.
func automatic(ctx context.Context, q *dbq.Queries, b dbq.BookForMetadataRow, meta dbq.BookMetadatum, fv fileValues, set MetadataSettings) (fileValues, error) {
	if !b.HardcoverID.Valid || meta.Source == "file" {
		return fv, nil
	}
	row, err := q.GetHCBook(ctx, b.HardcoverID.Int64)
	if errors.Is(err, sql.ErrNoRows) {
		return fv, nil // not fetched yet; the metadata job brings it
	}
	if err != nil {
		return fv, err
	}
	m, err := q.GetHCMatch(ctx, b.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fv, err
	}
	return merge(fv, bookFromRow(row), set, m.State == "confirmed").fileValues, nil
}

// Details returns a book's editable details.
func (s *Service) Details(ctx context.Context, bookID int64) (BookDetails, error) {
	return s.details(ctx, s.Store.RQ, bookID, s.MetadataSettings(ctx))
}

func (s *Service) details(ctx context.Context, q *dbq.Queries, bookID int64, set MetadataSettings) (BookDetails, error) {
	b, err := q.BookForMetadata(ctx, bookID)
	if err != nil {
		return BookDetails{}, err
	}
	shown, err := snapshot(ctx, q, b)
	if err != nil {
		return BookDetails{}, err
	}
	meta, _, fv, err := fileDetails(ctx, q, b)
	if err != nil {
		return BookDetails{}, err
	}
	auto, err := automatic(ctx, q, b, meta, fv, set)
	if err != nil {
		return BookDetails{}, err
	}
	e, err := loadEdits(ctx, q, bookID)
	return BookDetails{Values: shown, Automatic: auto, Edited: e.Fields()}, err
}

// EditDetails sets details by hand (the non-nil fields of change) and puts
// the fields named in reset back to their automatic values. A value that is
// the automatic one anyway is not kept as an edit.
func (s *Service) EditDetails(ctx context.Context, bookID int64, change Edits, reset []string) (BookDetails, error) {
	change.Cover = nil // covers are chosen with ChooseCover
	if err := change.clean(); err != nil {
		return BookDetails{}, err
	}
	for _, name := range reset {
		i := slices.IndexFunc(editFields, func(f editField) bool { return f.name == name })
		if i < 0 {
			return BookDetails{}, badEdit("there is no detail %q", name)
		}
		if editFields[i].isSet(&change) {
			return BookDetails{}, badEdit("%s is both set and reset", name)
		}
	}
	set := s.MetadataSettings(ctx)
	var out BookDetails
	s.editMu.Lock()
	defer s.editMu.Unlock()
	err := s.Store.InTx(ctx, func(q *dbq.Queries, _ *sql.Tx) error {
		t := now()
		b, err := q.BookForMetadata(ctx, bookID)
		if err != nil {
			return err
		}
		shown, err := snapshot(ctx, q, b)
		if err != nil {
			return err
		}
		meta, hasMeta, fv, err := fileDetails(ctx, q, b)
		if err != nil {
			return err
		}
		auto, err := automatic(ctx, q, b, meta, fv, set)
		if err != nil {
			return err
		}
		e, err := loadEdits(ctx, q, bookID)
		if err != nil {
			return err
		}
		// Only the fields named change; the others stay as shown.
		typed := fv
		for _, f := range editFields {
			switch {
			case f.isSet(&change):
				f.put(&change, &typed)
				f.take(&shown, typed)
				f.clear(&e)
				if f.same(typed, auto) {
					f.clear(&change)
				}
			case slices.Contains(reset, f.name):
				f.take(&shown, auto)
				f.clear(&e)
			}
		}
		if e, err = e.with(change); err != nil {
			return err
		}
		shown.SortTitle = ""
		if shown.Title == fv.Title {
			shown.SortTitle = fv.SortTitle
		}
		for _, name := range deref(change.Authors) {
			if err := q.SpellAuthor(ctx, dbq.SpellAuthorParams{Name: name, SortName: importer.AuthorSort(name)}); err != nil {
				return err
			}
		}
		if change.Series != nil {
			name := change.Series.Name
			if err := q.SpellSeries(ctx, dbq.SpellSeriesParams{Name: name, SortName: importer.SortTitle(name, shown.Language)}); err != nil {
				return err
			}
		}
		if err := writeDetails(ctx, q, bookID, shown, t); err != nil {
			return err
		}
		if !hasMeta {
			// Keep the file's details now, before they are gone. No
			// Hardcover book is noted, so a linked book still gets its details.
			if err := putFileDetails(ctx, q, bookID, fv, t); err != nil {
				return err
			}
		}
		if err := saveEdits(ctx, q, bookID, e, t); err != nil {
			return err
		}
		if err := q.PruneAuthors(ctx); err != nil {
			return err
		}
		if err := q.PruneSeries(ctx); err != nil {
			return err
		}
		out, err = s.details(ctx, q, bookID, set)
		return err
	})
	if err != nil {
		return BookDetails{}, err
	}
	s.publishLibrary([]int64{bookID})
	return out, nil
}

// with adds the fields set in change to e.
func (e Edits) with(change Edits) (Edits, error) {
	js, err := json.Marshal(change)
	if err == nil {
		err = json.Unmarshal(js, &e)
	}
	return e, err
}

func deref(p *[]string) []string {
	if p == nil {
		return nil
	}
	return *p
}

func putFileDetails(ctx context.Context, q *dbq.Queries, bookID int64, fv fileValues, t time.Time) error {
	js, err := json.Marshal(fv)
	if err != nil {
		return err
	}
	return q.UpsertBookMetadata(ctx, dbq.UpsertBookMetadataParams{BookID: bookID, Source: "hardcover", FileValues: string(js), AppliedAt: t})
}

// ---- covers ----

// KindCover is the job that shows a cover chosen by hand.
const KindCover = "hardcover.cover"

// CoverOption is a cover a book can show.
type CoverOption struct {
	Source        string // CoverFile, CoverHardcover
	URL           string // Hardcover's picture; empty for the file's cover
	Width, Height int    // 0 when unknown
	Main          bool   // the cover Hardcover shows for the book
	Current       bool   // what the book shows now
	EditionCover
}

// CoverOptions are the covers a book can show.
type CoverOptions struct {
	Choice  string // CoverAutomatic, CoverFile, CoverHardcover
	Linked  bool   // without a link there are no covers from Hardcover
	Options []CoverOption
}

// Covers lists the covers a book can show: the file's own, and those of the
// linked Hardcover book and its editions. It asks Hardcover while the owner
// waits, like a search.
func (s *Service) Covers(ctx context.Context, bookID int64) (CoverOptions, error) {
	b, meta, _, fv, e, err := s.readDetails(ctx, bookID)
	if err != nil {
		return CoverOptions{}, err
	}
	out := CoverOptions{Choice: CoverAutomatic, Linked: b.HardcoverID.Valid}
	if e.Cover != nil {
		out.Choice = e.Cover.Source
	}
	if fv.HadCover {
		o := CoverOption{Source: CoverFile, Current: meta.HcCover == 0}
		if p := s.paths(); p != nil {
			name := "full"
			if meta.FileCover == 1 {
				name = "file"
			}
			o.Width, o.Height = imageSize(p.CoverPath(b.Uuid, name))
		}
		out.Options = append(out.Options, o)
	}
	if !out.Linked {
		return out, nil
	}
	main, editions, err := s.Client.Covers(ctx, Interactive, b.HardcoverID.Int64)
	if err != nil {
		return CoverOptions{}, err
	}
	shown := ""
	if meta.HcCover == 1 {
		if shown = cmp.Or(meta.CoverUrl.String, meta.AutoCoverUrl.String); shown == "" {
			if row, err := s.Store.RQ.GetHCBook(ctx, meta.HcBookID.Int64); err == nil {
				shown = row.ImageUrl.String
			}
		}
	}
	for _, c := range rankCovers(main, editions, b.Language.String) {
		c.Current = c.URL == shown
		out.Options = append(out.Options, c)
	}
	return out, nil
}

// rankCovers orders Hardcover's covers, each picture once: the book's main
// one, then those in the book's language, then the others, the most popular
// editions first (as Hardcover sent them). Square ones, from audiobooks, come
// last in their group.
func rankCovers(main Cover, editions []EditionCover, language string) []CoverOption {
	lang, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(language, "_", "-")), "-")
	var out []CoverOption
	at := map[string]int{}
	if main.URL != "" {
		out = append(out, CoverOption{Source: CoverHardcover, URL: main.URL, Width: main.Width, Height: main.Height, Main: true})
		at[main.URL] = 0
	}
	for _, e := range editions {
		if i, ok := at[e.Cover.URL]; ok {
			if out[i].EditionID == 0 {
				out[i].EditionCover = e // the edition the main cover belongs to
			}
			continue
		}
		if e.Cover.URL == "" {
			continue
		}
		at[e.Cover.URL] = len(out)
		out = append(out, CoverOption{Source: CoverHardcover, URL: e.Cover.URL, Width: e.Cover.Width, Height: e.Cover.Height, EditionCover: e})
	}
	group := func(o CoverOption) int {
		n := 0
		if o.Main {
			return n
		}
		if o.Height > 0 && o.Width*10 >= o.Height*9 {
			n++
		}
		if lang != "" && o.LanguageCode != lang {
			n += 2
		}
		return n + 1
	}
	slices.SortStableFunc(out, func(a, b CoverOption) int { return group(a) - group(b) })
	return out
}

func imageSize(path string) (w, h int) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

type coverParams struct {
	BookID int64  `json:"bookId"`
	Source string `json:"source"`
	URL    string `json:"url,omitempty"`
}

// ChooseCover starts the job that shows the file's cover, a picture from
// Hardcover (url), or again whatever the settings say (CoverAutomatic).
func (s *Service) ChooseCover(ctx context.Context, bookID int64, source, imageURL string) (dbq.Job, error) {
	_, _, _, fv, _, err := s.readDetails(ctx, bookID)
	if err != nil {
		return dbq.Job{}, err
	}
	switch source {
	case CoverAutomatic:
		imageURL = ""
	case CoverFile:
		if imageURL = ""; !fv.HadCover {
			return dbq.Job{}, badEdit("the book file has no cover")
		}
	case CoverHardcover:
		if !hardcoverImage(imageURL) {
			return dbq.Job{}, badEdit("imageUrl must be a picture on Hardcover")
		}
	default:
		return dbq.Job{}, badEdit("unknown cover source %q", source)
	}
	return s.Jobs.Enqueue(ctx, KindCover, "Change a book's cover", coverParams{BookID: bookID, Source: source, URL: imageURL})
}

// hardcoverImage: the server only fetches pictures from Hardcover's hosts.
func hardcoverImage(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" &&
		(u.Hostname() == "hardcover.app" || strings.HasSuffix(u.Hostname(), ".hardcover.app"))
}

// runCover shows the chosen cover. The choice is kept only once the cover
// is there: when the picture cannot be fetched, the job fails and the book
// stays as it was. It shares a lane with the job that applies details, so
// the two never change a book's cover files at the same time.
func (s *Service) runCover(ctx context.Context, r *jobs.Run) (any, error) {
	var p coverParams
	if err := r.Decode(&p); err != nil {
		return nil, err
	}
	b, meta, hasMeta, fv, _, err := s.readDetails(ctx, p.BookID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil // deleted meanwhile
	}
	if err != nil {
		return nil, err
	}
	paths := s.paths()
	if paths == nil {
		return nil, errors.New("no data folder")
	}
	if !hasMeta {
		js, _ := json.Marshal(fv)
		meta = dbq.BookMetadatum{BookID: b.ID, Source: "hardcover", FileValues: string(js)}
	}

	var color *string // nil: the picture stays
	choice := &CoverChoice{Source: p.Source, URL: p.URL}
	switch p.Source {
	case CoverAutomatic:
		choice = nil
	case CoverFile:
		if meta.HcCover == 1 {
			c, err := showFileCover(paths, b.Uuid, &meta)
			if err != nil {
				return nil, fmt.Errorf("the file's cover: %w", err)
			}
			color = &c
		}
	case CoverHardcover:
		if meta.HcCover == 1 && meta.CoverUrl.String == p.URL {
			break
		}
		r.Progress(0.1, "Fetching the cover")
		data, err := s.download(ctx, p.URL)
		if err != nil {
			return nil, fmt.Errorf("the cover could not be fetched from Hardcover: %w", err)
		}
		if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil {
			return nil, fmt.Errorf("the cover from Hardcover is not a picture: %w", err)
		}
		c, err := showOtherCover(paths, b.Uuid, &meta, fv.HadCover, data, p.URL)
		if err != nil {
			return nil, err
		}
		color = &c
	}

	err = s.Store.InTx(ctx, func(q *dbq.Queries, _ *sql.Tx) error {
		t := now()
		e, err := loadEdits(ctx, q, b.ID)
		if err != nil {
			return err
		}
		e.Cover = choice
		if err := saveEdits(ctx, q, b.ID, e, t); err != nil {
			return err
		}
		if choice == nil {
			return nil // applyOne below does the rest
		}
		if _, err := refreshFileISBN(ctx, q, &meta); err != nil {
			return err
		}
		meta.AutoCoverUrl = sql.NullString{} // this cover is not the automatic one
		if color != nil {
			if err := q.SetBookCover(ctx, dbq.SetBookCoverParams{CoverColor: nullStr(*color), UpdatedAt: t, ID: b.ID}); err != nil {
				return err
			}
		}
		return q.UpsertBookMetadata(ctx, dbq.UpsertBookMetadataParams{
			BookID: b.ID, Source: meta.Source, HcBookID: meta.HcBookID, FileValues: meta.FileValues,
			FileCover: meta.FileCover, HcCover: meta.HcCover, CoverUrl: meta.CoverUrl, AutoCoverUrl: meta.AutoCoverUrl, AppliedAt: t,
		})
	})
	if err != nil {
		return nil, err
	}
	if choice == nil {
		s.refreshDetails(ctx, []int64{b.ID})
		if _, err := s.applyOne(ctx, b.ID, s.MetadataSettings(ctx), true); err != nil {
			return nil, err
		}
	}
	s.publishLibrary([]int64{b.ID})
	slog.InfoContext(ctx, fmt.Sprintf("Changed the cover of %q (%s).", b.Title, p.Source), "code", "HC-150", "book", b.ID)
	r.Progress(1, "Cover changed")
	return nil, nil
}
