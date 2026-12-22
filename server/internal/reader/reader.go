// Package reader is the server side of the web reader (GET /api/reader/...):
// the KEPUB's chapters and files, and the place to read on from.
package reader

import (
	"bookserver/internal/config"
	"bookserver/internal/events"
	"bookserver/internal/kobo"
	"bookserver/internal/store"
)

type Service struct {
	Store  *store.Store
	Paths  config.Paths
	Events *events.Broker
	// Kobo has the reading rules a web place shares with a Kobo's.
	Kobo *kobo.Service
	// PlaceChanged tells UIs that a book's place changed (the API's NotifyPlace).
	PlaceChanged func(bookID int64)

	files fileCache // open book files (files.go)
}
