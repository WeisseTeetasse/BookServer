// Package config holds runtime settings and the layout of the data directory.
//
// Everything the server writes lives under one data directory, so the whole
// installation can be moved, backed up or mounted into a container as one
// folder.
package config

import (
	"os"
	"path/filepath"
)

type Config struct {
	Addr        string   // listen address, e.g. ":8200"
	PublicURL   string   // address Kobos reach the server at, e.g. "http://192.0.2.3:8200" ("" = worked out per request)
	DataDir     string   // absolute path of the data directory
	UIDir       string   // serve the UI from this folder instead of the embedded one ("" = embedded, "-" = none)
	CORSOrigins []string // origins allowed to call the API from another host ("*" = any)
	Workers     int      // background job workers
	TestServer  bool     // shows other icons, to tell it from the real server
}

// Paths is the fixed layout inside the data directory. Feature code must use
// these instead of inventing its own locations.
type Paths struct {
	Root string
	DB   string // bookserver.db (SQLite)
	// ContentDB is the index of the books' text (search inside books). It
	// can be deleted at any time; it is rebuilt in the background.
	ContentDB string
	Books     string // books/<uuid>/<file>.epub|.kepub.epub
	Covers    string // covers/<uuid>/full.jpg and thumb.jpg
	Tmp       string // scratch space for uploads and conversions; emptied at startup

	// Incoming holds uploaded files until their import job has read them.
	// Unlike Tmp it survives restarts, so an interrupted import can resume.
	Incoming string
}

func NewPaths(root string) Paths {
	return Paths{
		Root:      root,
		DB:        filepath.Join(root, "bookserver.db"),
		ContentDB: filepath.Join(root, "content.db"),
		Books:     filepath.Join(root, "books"),
		Covers:    filepath.Join(root, "covers"),
		Tmp:       filepath.Join(root, "tmp"),

		Incoming: filepath.Join(root, "incoming"),
	}
}

// Ensure creates the directories and clears the scratch folder.
func (p Paths) Ensure() error {
	if err := os.RemoveAll(p.Tmp); err != nil {
		return err
	}
	for _, d := range []string{p.Root, p.Books, p.Covers, p.Tmp, p.Incoming} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// CoverPath returns the file for a book's cover; size is "small", "thumb", "full" or "file".
func (p Paths) CoverPath(bookUUID, size string) string {
	return filepath.Join(p.Covers, bookUUID, size+".jpg")
}
