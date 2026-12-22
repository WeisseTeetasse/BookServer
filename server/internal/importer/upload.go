package importer

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"time"

	"bookserver/internal/epub"
)

// MaxFileSize is the largest EPUB accepted in an upload.
const MaxFileSize = 2 << 30

// ErrNoFiles means an upload request carried no "files" parts.
var ErrNoFiles = errors.New("no files in the upload (send them as multipart parts named \"files\")")

// Stage reads an upload and stores every EPUB part in a new batch folder
// under incoming/, with its manifest. Parts that are not EPUBs are listed as
// rejected. On error, nothing stays behind.
func (im *Importer) Stage(ctx context.Context, mr *multipart.Reader, duplicates string) (Batch, error) {
	b := Batch{ID: randomID(), Duplicates: duplicates, StagedAt: time.Now().UTC(), Files: []StagedFile{}, Rejected: []Failure{}}
	if b.Duplicates != DuplicatesAdd {
		b.Duplicates = DuplicatesReview
	}
	dir := im.batchDir(b.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return b, err
	}
	ok := false
	defer func() {
		if !ok {
			im.Unstage(b)
		}
	}()

	parts := 0
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return b, fmt.Errorf("reading upload: %w", err)
		}
		if ctx.Err() != nil {
			return b, ctx.Err()
		}
		if part.FormName() != "files" {
			part.Close()
			continue
		}
		parts++
		name := cleanUploadName(part.FileName())
		f, reason, err := im.stageOne(part, dir, fmt.Sprintf("%05d.epub", parts), name)
		part.Close()
		if err != nil {
			return b, err
		}
		if reason != "" {
			b.Rejected = append(b.Rejected, Failure{File: name, Error: reason})
			continue
		}
		b.Files = append(b.Files, f)
	}
	if parts == 0 {
		return b, ErrNoFiles
	}
	data, err := json.Marshal(b)
	if err != nil {
		return b, err
	}
	if err := os.WriteFile(filepath.Join(dir, manifestName), data, 0o644); err != nil {
		return b, err
	}
	ok = true
	return b, nil
}

const manifestName = "manifest.json"

func (im *Importer) loadBatch(id string) (Batch, error) {
	var b Batch
	if id == "" || id != filepath.Base(id) {
		return b, errors.New("no batch")
	}
	data, err := os.ReadFile(filepath.Join(im.batchDir(id), manifestName))
	if err != nil {
		return b, err
	}
	err = json.Unmarshal(data, &b)
	return b, err
}

// stageOne writes one part to the incoming folder. A non-empty reason means
// the part was refused (and nothing was kept); err is for broken uploads.
func (im *Importer) stageOne(r io.Reader, dir, rel, name string) (StagedFile, string, error) {
	if !Importable(name) {
		return StagedFile{}, "not an EPUB file (only .epub and .kepub can be imported)", nil
	}
	br := bufio.NewReader(r)
	head, _ := br.Peek(4)
	if !epub.IsZip(head) {
		return StagedFile{}, "not an EPUB file (the content is not a ZIP archive)", nil
	}
	full := filepath.Join(dir, rel)
	out, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return StagedFile{}, "", err
	}
	h := sha256.New()
	limit := int64(MaxFileSize)
	if im.MaxFileSize > 0 {
		limit = im.MaxFileSize
	}
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(br, limit+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(full)
		return StagedFile{}, "", fmt.Errorf("receiving %s: %w", name, err)
	}
	if n > limit {
		os.Remove(full)
		return StagedFile{}, fmt.Sprintf("file is larger than %d MiB", limit>>20), nil
	}
	return StagedFile{Name: name, Path: rel, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, "", nil
}

// Unstage removes a batch folder (after its import, or when the upload
// failed or could not be queued).
func (im *Importer) Unstage(b Batch) {
	if b.ID != "" {
		os.RemoveAll(im.batchDir(b.ID))
	}
}

func (im *Importer) batchDir(id string) string {
	return filepath.Join(im.Paths.Incoming, filepath.Base(id))
}

func (im *Importer) incomingPath(b Batch, f StagedFile) string {
	return filepath.Join(im.batchDir(b.ID), filepath.Base(f.Path))
}

// Sweep removes batch folders that no queued or running import job refers
// to and that are older than minAge (an upload in progress is younger). Run
// it at startup and now and then: cancelled jobs leave their files behind.
func (im *Importer) Sweep(ctx context.Context, minAge time.Duration) error {
	rows, err := im.Store.RQ.ImportJobParams(ctx)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, raw := range rows {
		var p JobParams
		if json.Unmarshal([]byte(raw), &p) == nil && p.Batch != "" {
			keep[p.Batch] = true
		}
	}
	entries, err := os.ReadDir(im.Paths.Incoming)
	if err != nil {
		return err
	}
	removed := 0
	for _, e := range entries {
		if keep[e.Name()] {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < minAge {
			continue
		}
		if os.RemoveAll(filepath.Join(im.Paths.Incoming, e.Name())) == nil {
			removed++
		}
	}
	if removed > 0 {
		slog.Info(fmt.Sprintf("Removed %d unfinished upload(s) older than a day.", removed), "code", "IMP-140")
	}
	return nil
}

// SweepLoop runs Sweep at start and every interval until ctx ends.
func (im *Importer) SweepLoop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := im.Sweep(ctx, 24*time.Hour); err != nil && ctx.Err() == nil {
			slog.Error("Could not clean up old unfinished uploads", "code", "IMP-901", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Importable reports whether a file name is one the import accepts: EPUB,
// or Kobo's KEPUB (an EPUB with extra markup; it is stored as the book's
// EPUB and works everywhere an EPUB does).
func Importable(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".epub" || ext == ".kepub"
}

// uploadNameEscapes undoes what browsers (and curl) do to a file name in a
// multipart header: a double quote and line breaks are sent percent-encoded,
// nothing else is.
var uploadNameEscapes = strings.NewReplacer("%22", `"`, "%0D", "", "%0A", "", "%0d", "", "%0a", "")

func cleanUploadName(name string) string {
	name = uploadNameEscapes.Replace(name)
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == ".." || name == "/" || name == "" {
		return "unnamed"
	}
	return name
}

func randomID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
