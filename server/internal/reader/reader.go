// Package reader is the server side of the web reader (GET /api/reader/...):
// the KEPUB's chapters and files, and the place to read on from.
package reader

import (
	"context"

	"bookserver/internal/config"
	"bookserver/internal/content"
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
	// Settle reads a query the way the search inside books does
	// (content.Index.Settle), so that Find counts the matches the search did.
	Settle func(context.Context, content.Query) (content.Query, error)

	files fileCache // open book files (files.go)
}
